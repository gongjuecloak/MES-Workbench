using System;
using System.IO;
using System.Threading.Tasks;
using System.Reflection;
using System.Windows.Forms;
using Microsoft.Web.WebView2.WinForms;
using Microsoft.Web.WebView2.Core;

internal partial class Desk {
    const string oldSite="http://192.168.30.18:8081";
    async Task ReadGlue(WorkRequest req){
        try{
            for(int n=0;sharedEnvironment==null&&n<150&&!aborted;n++)await Task.Delay(80);
            if(sharedEnvironment==null)throw new Exception("工作台浏览器未就绪");
            bool trace=req.action=="glue-history";
            if(!trace&&req.action!="glue-old")throw new Exception("不支持的旧 MES 查询");
            await GlueView(req,trace);
            SendWorkbench(new{done=true});
        }catch(Exception ex){if(!aborted)SendWorkbench(new{fatal=ex.Message});}
    }
    async Task GlueView(WorkRequest req,bool trace){
        string side=trace?"history":"old",site=oldSite;
        var page=new WebView2{Dock=DockStyle.Fill,TabStop=false};
        Controls.Add(page);page.SendToBack();
        var completed=new TaskCompletionSource<bool>();
        var loaded=new TaskCompletionSource<bool>();
        try{
            await page.EnsureCoreWebView2Async(sharedEnvironment);
            var core=page.CoreWebView2;
            core.Settings.IsPasswordAutosaveEnabled=false;
            core.Settings.IsGeneralAutofillEnabled=false;
            core.Settings.AreDefaultScriptDialogsEnabled=false;
            core.Settings.IsWebMessageEnabled=true;
            core.NewWindowRequested+=(s,e)=>e.Handled=true;
            core.NavigationStarting+=(s,e)=>{
                Uri u;
                if(!Uri.TryCreate(e.Uri,UriKind.Absolute,out u)||u.GetLeftPart(UriPartial.Authority)!=site)e.Cancel=true;
            };
            core.NavigationCompleted+=(s,e)=>loaded.TrySetResult(e.IsSuccess);
            var marker=Guid.NewGuid().ToString("N");
            core.WebMessageReceived+=(s,e)=>{
                if(aborted||completed.Task.IsCompleted||!activeWork||output==null)return;
                Uri u;
                if(!Uri.TryCreate(e.Source,UriKind.Absolute,out u)||u.GetLeftPart(UriPartial.Authority)!=site)return;
                try{
                    string body=e.TryGetWebMessageAsString();
                    if(body==null||!body.StartsWith(marker,StringComparison.Ordinal))return;
                    string payload=body.Substring(marker.Length);
                    if(payload.Length>4194304)throw new Exception("旧 MES 明细超过单次读取上限");
                    output.WriteLine("{\"side\":\""+side+"\",\"payload\":"+payload+"}");
                    if(payload.StartsWith("{\"end\":true",StringComparison.Ordinal))completed.TrySetResult(true);
                }catch(Exception ex){completed.TrySetException(ex);}
            };
            core.Navigate(site+"/");
            var clock=System.Diagnostics.Stopwatch.StartNew();
            while(!loaded.Task.IsCompleted&&!aborted&&clock.ElapsedMilliseconds<19500)await Task.Delay(80);
            if(aborted)return;
            if(!loaded.Task.IsCompleted||!loaded.Task.Result)throw new Exception("报表页面未载入，请检查内网连接");
            string js;
            using(var file=Assembly.GetExecutingAssembly().GetManifestResourceStream("old-report.js"))
            using(var sr=new StreamReader(file))js=sr.ReadToEnd();
            string args=json.Serialize(new{day=req.batch,stage=trace?"":req.barcodes,codes=trace?req.barcodes.Split('\n'):new string[0]});
            string script="(()=>{const send=o=>chrome.webview.postMessage('"+marker+"'+JSON.stringify(o));("+js+")("+args+",send).then(data=>send({end:true,data}),e=>send({end:true,error:String(e.message||e)}));})()";
            await core.ExecuteScriptAsync(script);
            clock.Restart();
            while(!completed.Task.IsCompleted&&!aborted&&clock.ElapsedMilliseconds<(trace?180000:240000))await Task.Delay(95);
            if(aborted)return;
            if(!completed.Task.IsCompleted)throw new Exception("取数超时，请检查报表页面");
            await completed.Task;
        }catch(Exception e){if(!aborted)SendWorkbench(new{side,payload=new{end=true,error=e.Message}});}
        finally{ReleaseReader(page);}
    }
}
