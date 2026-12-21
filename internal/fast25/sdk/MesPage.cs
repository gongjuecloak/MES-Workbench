using System;
using System.IO;
using System.Linq;
using System.Runtime.CompilerServices;
using System.Text;
using System.Text.RegularExpressions;
using System.Threading;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using Microsoft.Web.WebView2.Core;

namespace Mes.Fast19
{
    // One initialized WebView2, already logged in and navigated by the host. Call on the UI thread.
    public sealed class MesPage
    {
        private readonly CoreWebView2 view;
        private readonly Settings settings;
        private static readonly Lazy<string> Script = new Lazy<string>(LoadScript);
        private static readonly ConditionalWeakTable<CoreWebView2, Gate> Gates =
            new ConditionalWeakTable<CoreWebView2, Gate>();
        private sealed class Gate { public int Busy; public bool TimedOut; }
        private static readonly SemaphoreSlim ScanLock = new SemaphoreSlim(1,1);

        public MesPage(CoreWebView2 view, Settings options)
        {
            if (view == null || options == null) throw new ArgumentNullException();
            this.view = view;
            settings = options.ValidatedCopy();
        }

        private static string LoadScript()
        {
            using (var stream = typeof(MesPage).Assembly.GetManifestResourceStream("query.js"))
            {
                if (stream == null) throw new InvalidOperationException("缺少嵌入资源 query.js");
                using (var reader = new StreamReader(stream, Encoding.UTF8)) return reader.ReadToEnd();
            }
        }

        public async Task<FlowCard> ReadCardAsync(string barcode)
        {
            string sn = (barcode ?? "").Trim().ToUpperInvariant();
            return new FlowCard(settings.Origin, sn, await ExecuteAsync("card", sn, "detail"));
        }
        public async Task<string> ReadRouteDataAsync(string mode,string sn,string input){
            if(!Stations.IsRouteLookup(mode))throw new InvalidOperationException("只允许工艺反查页面");
            var answer=await ExecuteAsync(mode,sn,input);
            if(answer.Length!=2||answer[0]!="OK")throw new InvalidOperationException("反查结果不完整");
            return answer[1];
        }

        private void Check(FlowCard card)
        {
            if (card == null || card.Origin != settings.Origin || card.Completed != true || card.NextMode == null)
                throw new InvalidOperationException("请核对流程卡来源、完成状态及站点配置。");
        }

        public sealed class MoldOptions
        {
            internal readonly FlowCard Card;
            internal readonly string[] Ids;
            public string[] Codes { get { return (string[])Ids.Clone(); } }
            public readonly string Evidence;
            internal MoldOptions(FlowCard card, string[] data)
            {
                Card = card;
                Ids = new JavaScriptSerializer().Deserialize<string[]>(data[0]);
                Evidence = data[1];
            }
        }

        public async Task<MoldOptions> FindMoldsAsync(FlowCard card)
        {
            Check(card);
            if (card.NextMode != "mold") throw new InvalidOperationException("下道工序不是入模成型");
            return new MoldOptions(card, await ExecuteAsync("lookup", card.Material, card.RequiredMold));
        }

        public async Task<ProbeResult> ProbeNextAsync(FlowCard card, MoldOptions molds = null, string moldCode = null)
        {
            Check(card);
            var mode = card.NextMode;
            string target = Stations.Clean(card.Next);
            if (mode == "dispatch")
                target = new JavaScriptSerializer().Serialize(new[]{card.WorkOrder, card.PlanDate});
            if (mode == "mold")
            {
                if (molds == null || molds.Card != card || !molds.Ids.Contains(moldCode))
                    throw new InvalidOperationException("请选择当前流程卡匹配的模具");
                target = moldCode;
            }
            return new ProbeResult(card, await ExecuteAsync(mode, card.Barcode, target));
        }

        async void MonitorScan(Func<bool> active,string path,string id,CancellationToken token)
        {
            try{
                while(!token.IsCancellationRequested && active() && OnPage(path))
                    await Task.Delay(60,token);
                if(!token.IsCancellationRequested)
                    await view.ExecuteScriptAsync("window.dispatchEvent(new Event('"+id+"'))");
            }catch(OperationCanceledException){}catch(InvalidOperationException){}catch(System.Runtime.InteropServices.COMException){}
        }

        // Outer deadlines cover the entire page operation, including missing web messages.
        static int Deadline(string mode){
            switch(mode){
                case "parents":return 115000;
                case "workplace":return 90000;
                case "card":return 72000; // 18 + 8 + 20 + 20 seconds plus bridge overhead
                case "lookup":case "dispatch":return 22000;
                case "mold":case "inspect":return 38000;
                case "recv":case "move":return 35000;
                default:return 30000;
            }
        }
        static string Stage(string mode){
            switch(mode){
                case "card":return "流程卡";
                case "lookup":return "模具关系";
                case "dispatch":return "派工核对";
                case "mold":return "入模成型";
                case "inspect":return "工序检验";
                case "recv":return "接收";
                case "move":return "移转";
                case "report":return "报工";
                default:return "工艺路线反查";
            }
        }

        private bool OnPage(string path)
        {
            Uri uri;
            return Uri.TryCreate(view.Source, UriKind.Absolute, out uri) &&
                uri.GetLeftPart(UriPartial.Authority) == settings.Origin && uri.AbsolutePath == path;
        }

        internal static void Validate(string mode, string sn, string target, bool allow)
        {
            Stations.PathFor(mode);
            if (!Stations.IsRead(mode) && !allow) throw new InvalidOperationException("实测开关已关闭");
            if (mode != "lookup" && (!Regex.IsMatch(sn ?? "", @"\A[A-Z0-9][A-Z0-9._-]{5,60}\z") ||
                sn.StartsWith("EMP", StringComparison.Ordinal))) throw new ArgumentException("条码格式不符");
            if (!Stations.IsRead(mode) && mode != "mold" && Stations.ModeFor(target) != mode)
                throw new InvalidOperationException("工序与实测页面不匹配");
        }

        internal async Task<string[]> ExecuteAsync(string mode, string sn, string target, string expectedCode="", Func<bool> active=null)
        {
            Validate(mode, sn, target, settings.EnableProbe);
            string path = Stations.PathFor(mode);
            if (!OnPage(path) || !view.Settings.IsWebMessageEnabled)
                throw new InvalidOperationException("请启用 WebMessage 并打开 " + path);
            var gate = Gates.GetValue(view, _ => new Gate());
            if (gate.TimedOut) throw new InvalidOperationException("上次请求超时，请重建该浏览器控件");
            if (Interlocked.Exchange(ref gate.Busy, 1) != 0) throw new InvalidOperationException("此页面正在工作");
            bool locked = false;
            try
            {
                if (!Stations.IsRead(mode))
                {
                    locked = ScanLock.Wait(0);
                    if (!locked) throw new InvalidOperationException("请串行执行实测");
                }
                var json = new JavaScriptSerializer();
                string id = "mes-" + Guid.NewGuid().ToString("N");
                var done = new TaskCompletionSource<string>();
                EventHandler<CoreWebView2WebMessageReceivedEventArgs> handler = (sender, e) =>
                {
                    if (e.Source.Split('?','#')[0] != settings.Origin + path) return;
                    string msg;
                    try { msg = e.TryGetWebMessageAsString(); } catch { return; }
                    if (msg != null && msg.StartsWith(id, StringComparison.Ordinal))
                        done.TrySetResult(msg.Substring(id.Length));
                };
                var args = json.Serialize(new[] {mode, sn, target,expectedCode});
                var employee = json.Serialize(new {id = settings.EmployeeId, name = settings.EmployeeName});
                bool managed=active!=null&&!Stations.IsRead(mode);
                if(managed&&!active())throw new OperationCanceledException("实测已停止");
                // This capability exists only for the lifetime of one locked scan.
                var guard=managed?
                    "let live=true;const cancel=()=>{live=false};window.addEventListener('"+id+"',cancel,{once:true});"+
                    "const workbenchActive=()=>live&&location.origin==="+json.Serialize(settings.Origin)+
                    "&&location.pathname==="+json.Serialize(path)+"&&window.top===window;\n":"";
                var script = "(()=>{if(location.origin!==" + json.Serialize(settings.Origin) +
                    "||location.pathname!==" + json.Serialize(path) + ")return false;\n" +
                    "const employee=" + employee + ";\n" + guard + Script.Value +
                    "\nconst finish=v=>{"+(managed?"live=false;window.removeEventListener('"+id+"',cancel);":"")+
                    "window.chrome.webview.postMessage('" + id + "'+JSON.stringify(v))};" +
                    "request(..." + args + ").then(finish,e=>finish(['ERROR',String(e.message||e)]));return true})()";
                var monitor=managed?new CancellationTokenSource():null;
                if(managed)MonitorScan(active,path,id,monitor.Token);
                view.WebMessageReceived += handler;
                try
                {
                    if (await view.ExecuteScriptAsync(script) != "true")
                        throw new InvalidOperationException("无法启动页面操作");
                    using (var timer = new CancellationTokenSource())
                    {
                        if (await Task.WhenAny(done.Task, Task.Delay(Deadline(mode), timer.Token)) != done.Task)
                        {
                            gate.TimedOut = true;
                            if(managed){
                                try{await view.ExecuteScriptAsync("window.dispatchEvent(new Event('"+id+"'))");}
                                catch(InvalidOperationException){}catch(System.Runtime.InteropServices.COMException){}
                            }
                            throw new TimeoutException(Stage(mode)+" · "+(Deadline(mode)/1000)+" 秒未返回结果。"+
                                (Stations.IsRead(mode)?"读取超时":"请先核对 MES 记录，勿重复扫码"));
                        }
                        timer.Cancel();
                    }
                    if (!OnPage(path)) throw new InvalidOperationException("页面发生变化，结果未确认");
                    var result = json.Deserialize<string[]>(await done.Task);
                    if (result == null || result.Length < 2) throw new InvalidOperationException("页面反馈为空");
                    if (result[0] == "ERROR") throw new InvalidOperationException(result[1]);
                    return result;
                }
                finally { view.WebMessageReceived -= handler;
                    if(monitor!=null){monitor.Cancel();monitor.Dispose();} }
            }
            finally
            {
                if (locked) ScanLock.Release();
                Interlocked.Exchange(ref gate.Busy, 0);
            }
        }
    }
}
