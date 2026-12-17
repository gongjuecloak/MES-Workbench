using System.Threading.Tasks;
using System.Linq;
using System.Collections.Generic;
using System;
using System.IO;
using System.Text;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Windows.Forms;
using System.Drawing;
using Microsoft.Web.WebView2.WinForms;
using Microsoft.Web.WebView2.Core;
using Mes.Fast19;

internal partial class Desk : Form {
    readonly string card=Stations.PathFor("card"),trans=Stations.PathFor("recv"),rel=Stations.PathFor("lookup"),mold=Stations.PathFor("mold"),rep=Stations.PathFor("report");
    string pageIssue="";
    string expiredMessage {get{return pageIssue.Length>0?pageIssue:"工作台已登录，MES 流程卡页面仍要求登录。请确认使用内网正式库账号，重新登录后再查询。";}}
    bool loginRequired;
    void RequireLogin(){
        signedIn=false;
        loginRequired=true;
        batchId=null;
        if(busy)stop=true;
        info.Text=expiredMessage;
    }
    void LoginState(){
        if(broken||web.Source==null||web.Source.GetLeftPart(UriPartial.Authority)!=host)return;
        if(web.Source.AbsolutePath.Contains("login")){
            if(!signingIn)RequireLogin();
            return;
        }
        if(!signedIn){
            go.Enabled=false;
            info.Text="正在确认登录状态…";
        }
    }
    async Task CheckSession(){
        if(signedIn||broken||web.Source==null||web.Source.AbsolutePath.Contains("login")||web.Source.GetLeftPart(UriPartial.Authority)!=host)return;
        try{
            var result=await web.ExecuteScriptAsync("location.origin==="+json.Serialize(host)+"&&!location.pathname.includes('login')&&!!document.querySelector('input[placeholder*=批次号码查询],.v-menu__title')&&!document.querySelector('input[type=password]')");
            if(result=="true"&&!signedIn&&!web.Source.AbsolutePath.Contains("login")){
                pageIssue="";
                loginRequired=false;
                signedIn=true;
                UpdateButtons();
                info.Text="已登录  ·  输入条码后按回车查询";
                input.Focus();
            }
        }
        catch(Exception){
        }
    }
    async void Init(object o,EventArgs args){
        try{
            // These are dedicated, hidden workbench pages. Chromium otherwise batches short
            // timer callbacks into one-second ticks, including each flow card poll.
            var options=new CoreWebView2EnvironmentOptions();
            options.AdditionalBrowserArguments="--disable-background-timer-throttling";
            var env=await CoreWebView2Environment.CreateAsync(null,Path.Combine(Entry.dir,"WebProfile"),options);
            sharedEnvironment=env;
            await web.EnsureCoreWebView2Async(env);
            var core=web.CoreWebView2;
            core.Settings.IsWebMessageEnabled=true;
            core.Settings.IsPasswordAutosaveEnabled=false;
            core.Settings.IsGeneralAutofillEnabled=false;
            core.NewWindowRequested+=(s,e)=>e.Handled=true;
            core.Settings.AreDefaultScriptDialogsEnabled=false;
            core.ScriptDialogOpening+=(s,e)=>{};
            core.NavigationStarting+=(s,e)=>{
                Uri u;
                if(!Uri.TryCreate(e.Uri,UriKind.Absolute,out u)||u.GetLeftPart(UriPartial.Authority)!=host)e.Cancel=true;
            };
            core.ProcessFailed+=(s,e)=>{
                if(e.ProcessFailedKind.ToString().Contains("Browser")||e.ProcessFailedKind.ToString().Contains("Render")){
                    broken=true;
                    stop=true;UpdateButtons();
                    info.Text="MES 浏览器进程启动失败，请重新启动程序。";
                }
            };
            core.SourceChanged+=(s,e)=>LoginState();
            var timer=new System.Windows.Forms.Timer{
                Interval=150
            };
            timer.Tick+=async(s,e)=>{
                if(!signedIn&&!broken){
                    timer.Stop();
                    await CheckSession();
                    if(!IsDisposed)timer.Start();
                }
            };
            FormClosed+=(s,e)=>timer.Dispose();
            timer.Start();
            core.NavigationCompleted+=(s,e)=>{
                if(!e.IsSuccess&&!broken&&!signedIn&&e.WebErrorStatus!=CoreWebView2WebErrorStatus.OperationCanceled){broken=true;info.Text="MES 页面加载失败 · "+e.WebErrorStatus;}
            };
            ready=true;
            go.Enabled=false;
            info.Text="正在连接 MES…";

        }
        catch(Exception e){
            broken=true;
            info.Text="浏览器启动失败："+e.Message;
        }
    }

    string PathFor(string mode){
        return Stations.PathFor(mode);
    }
    async Task Open(string path,WebView2 reader=null){
        var page=reader??web;
        if(page.Source!=null&&page.Source.AbsolutePath==path){
            await page.ExecuteScriptAsync("window.__oldDoc=true");
            page.CoreWebView2.Reload();
        }
        else page.CoreWebView2.Navigate(host+path);
        var pageClock=System.Diagnostics.Stopwatch.StartNew();
        while(pageClock.ElapsedMilliseconds<14000){
            await Task.Delay(45);
            if(aborted)throw new OperationCanceledException();
            if(broken)break;
            if(page.Source==null)continue;
            if(page.Source.AbsolutePath.Contains("login")){
                RequireLogin();
                throw new Exception(expiredMessage);
            }
            if(page.Source.AbsolutePath!=path)continue;
            string selector=path.EndsWith("bom-tree")?"input[placeholder*=请选择BOM]":path.StartsWith("/project/")||path.StartsWith("/mdm/")||path.StartsWith("/pmc/")?"th[colid]":path.EndsWith("processTaskList")?"input[placeholder*=工序名称]":path==mold||path==rep||path==rel||path==trans?"button":path==card?"input[placeholder*=批次号码查询]":".el-select.template-select";
            if(await page.ExecuteScriptAsync("!window.__oldDoc&&location.pathname==='"+path+"'&&!!document.querySelector('"+selector+"')")=="true")return;
        }
        throw new Exception("MES 页面未就绪 · "+(path==card?"流程卡":path==rel?"模具关系":path==mold?"入模成型":"工序或路线页面")+"加载超时，请检查网络与权限");
    }

    async Task<string[]> Query(string mode,string sn,string current="",WebView2 reader=null){
        if(loginRequired||!signedIn||stop)throw new OperationCanceledException(loginRequired?expiredMessage:"已停止");
        var page=reader??web;
        if(!Stations.IsRead(mode)&&(!probeActive||!busy||!config.EnableProbe||!activeCodes.Contains(sn)))throw new InvalidOperationException("此条码未选择实测");
        if(broken||page!=web&&mode!="card"&&mode!="dispatch")throw new InvalidOperationException();
        try{
            NextStep step;
            string expected="";
            if(!Stations.IsRead(mode)){
                string selected;
                if(!activeTargets.TryGetValue(sn,out selected)||Stations.ModeFor(selected)!=mode||
                    (mode!="mold"&&selected!=current))throw new InvalidOperationException("实测目标不匹配，未扫码");
                if(snapshot[sn][1]=="否"&&Stations.ProcessCodes.ContainsKey(selected))expected=Stations.ProcessCodes[selected];
            }
            if(!Stations.IsRead(mode)&&projected.TryGetValue(sn,out step)){
                string station=Stations.Clean(step.Process.Split('(','（')[0]);
                if(mode!=Stations.ModeFor(station)||(mode!="mold"&&station!=current))
                    throw new InvalidOperationException("预计站点与当前操作不一致，未扫码");
                expected=step.ProcessCode;
            }
            return await new MesPage(page.CoreWebView2,config).ExecuteAsync(mode,sn,current,expected,
                !Stations.IsRead(mode)&&activeWork&&page==web ? (Func<bool>)(()=>activeWork&&busy&&probeActive&&!stop&&!aborted&&!broken&&signedIn&&!loginRequired&&activeCodes.Contains(sn)) : null);
        }
        catch(TimeoutException){
            if(!Stations.IsRead(mode)||page==web){stop=true;broken=true;batchId=null;}
            throw;
        }
    }
    CoreWebView2Environment sharedEnvironment;
    readonly List<WebView2> readers=new List<WebView2>();

    void ReleaseReader(WebView2 page){
        if(page==null||page==web)return;
        readers.Remove(page);
        Controls.Remove(page);
        page.Dispose();
    }
    async Task<WebView2> NewReader(bool forRoute=false){
        var page=new WebView2{
            Dock=DockStyle.Fill,TabStop=false
        };
        try{
            Controls.Add(page);
            page.SendToBack();

            await page.EnsureCoreWebView2Async(sharedEnvironment);
            var core=page.CoreWebView2;
            core.Settings.IsWebMessageEnabled=true;
            core.Settings.IsPasswordAutosaveEnabled=false;
            core.Settings.IsGeneralAutofillEnabled=false;
            core.NewWindowRequested+=(s,e)=>e.Handled=true;
            core.Settings.AreDefaultScriptDialogsEnabled=false;
            core.ScriptDialogOpening+=(s,e)=>{};
            core.NavigationStarting+=(s,e)=>{
                Uri u;
                if(!Uri.TryCreate(e.Uri,UriKind.Absolute,out u)||u.GetLeftPart(UriPartial.Authority)!=host)e.Cancel=true;
            };
            if(!forRoute)readers.Add(page);
            return page;
        }
        catch{
            ReleaseReader(page);
            return null;
        }
    }

}
