using System;
using System.IO;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Threading;
using System.Windows.Forms;
using System.Web.Script.Serialization;

public static class Entry {
    [DllImport("kernel32.dll",CharSet=CharSet.Unicode,SetLastError=true)] static extern IntPtr LoadLibrary(string path);
    public static string dir;
    static Desk current;
    internal static Exception failure;
    static string currentProfile;
    static bool initialized;
    static readonly object gate=new object();
    static byte[] Resource(string name){
        using(var s=typeof(Entry).Assembly.GetManifestResourceStream(name))using(var b=new MemoryStream()){
            s.CopyTo(b);return b.ToArray();
        }
    }
    static void Prepare(){
        if(initialized)return;
        // Both WebView2 bindings must resolve the same Core assembly instance.
        var core=Assembly.Load(Resource("Microsoft.Web.WebView2.Core.dll"));
        var forms=Assembly.Load(Resource("Microsoft.Web.WebView2.WinForms.dll"));
        AppDomain.CurrentDomain.AssemblyResolve+=(o,e)=>{
            string name=new AssemblyName(e.Name).Name;
            if(name==core.GetName().Name)return core;
            if(name==forms.GetName().Name)return forms;
            return null;
        };
        string path=Path.Combine(Path.GetDirectoryName(typeof(Entry).Assembly.Location),"WebView2Loader.dll");
        byte[] bytes=Resource("WebView2Loader.dll");
        if(!File.Exists(path)){
            try{using(var f=new FileStream(path,FileMode.CreateNew,FileAccess.Write))f.Write(bytes,0,bytes.Length);}
            catch(IOException){if(!File.Exists(path))throw;}
        }
        if(!System.Linq.Enumerable.SequenceEqual(bytes,File.ReadAllBytes(path)))throw new IOException("WebView2 组件校验失败");
        if(LoadLibrary(path)==IntPtr.Zero)throw new System.ComponentModel.Win32Exception();
        Application.EnableVisualStyles();
        initialized=true;
    }
    static Desk View(string profile,string origin){
        if(current!=null&&!current.IsDisposed&&profile==currentProfile&&current.Usable)return current;
        if(current!=null&&!current.IsDisposed){
            try{current.Invoke(new Action(current.Close));}catch(InvalidOperationException){}
        }
        current=null;failure=null;
        currentProfile=profile;
        dir=Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),"SMOMWorkbench","Status",profile);
        var started=new ManualResetEventSlim(false);
        string phase="初始化线程";
        Exception error=null;
        var ui=new Thread(()=>{
            try{
                phase="初始化查询视图";
                Application.SetUnhandledExceptionMode(UnhandledExceptionMode.ThrowException,true);
                var view=new Desk(origin);
                phase="创建窗口句柄";
                var handle=view.Handle;
                phase="启动消息循环";
                using(var loop=new ApplicationContext()){
                    view.Disposed+=(s,e)=>loop.ExitThread();
                    view.BeginInvoke(new Action(()=>{
                        view.InitializeHidden();
                        current=view;
                        started.Set();
                    }));
                    Application.Run(loop);
                }
            }catch(Exception ex){error=ex;failure=ex;}
            finally{started.Set();}
        });
        ui.IsBackground=true;
        ui.SetApartmentState(ApartmentState.STA);
        ui.Start();
        if(!started.Wait(8500))throw new TimeoutException("内置页面初始化超时 · "+phase);
        if(error!=null)throw error;
        if(current==null)throw new InvalidOperationException("内置页面未启动");
        return current;
    }
    public static int Execute(string args){
        var serializer=new JavaScriptSerializer{MaxJsonLength=4194304};
        var req=serializer.Deserialize<WorkRequest>(args);
        using(var handle=new Microsoft.Win32.SafeHandles.SafeFileHandle(new IntPtr(req.output),false))
        using(var stream=new FileStream(handle,FileAccess.Write,16384,false))
        using(var writer=new StreamWriter(stream,new System.Text.UTF8Encoding(false)){AutoFlush=true})
        using(var cancel=new EventWaitHandle(false,EventResetMode.ManualReset)){
            cancel.SafeWaitHandle=new Microsoft.Win32.SafeHandles.SafeWaitHandle(new IntPtr(req.cancel),false);
            lock(gate){
                try{
                    if(req.action=="close"){
                        if(current!=null&&currentProfile==req.profile&&!current.IsDisposed)
                            current.Invoke(new Action(current.Close));
                        return 0;
                    }
                    Prepare();
                    var view=View(req.profile,req.origin);
                    view.RunInView(req,writer,cancel);
                    return 0;
                }catch(Exception e){
                    writer.WriteLine(serializer.Serialize(new{fatal=req.action=="login"?"内网页面登录未完成":(failure??e).GetBaseException().Message}));
                    return 1;
                }
            }
        }
    }
}
internal sealed class WorkRequest {
    public string operatorId {get;set;}
    public string operatorName {get;set;}
    public string action {get;set;}
    public string account {get;set;}
    public string password {get;set;}
    public string barcodes {get;set;}
    public string batch {get;set;}
    public bool probe {get;set;}
    public int parallelism {get;set;}
    public string origin {get;set;}
    public long output {get;set;}
    public long cancel {get;set;}
    public string profile {get;set;}
}
