using System;
using System.Linq;
using System.Threading.Tasks;
using System.Windows.Forms;

internal partial class Desk {
    string batchId;
    bool signingIn;
    bool activeWork,aborted;
    System.IO.TextWriter output;
    public bool Usable {get{return !broken&&!aborted;}}
    void SendWorkbench(object value){
        output.WriteLine(json.Serialize(value));
    }
    public void RunInView(WorkRequest req,System.IO.TextWriter writer,System.Threading.WaitHandle cancel){
        var completed=new TaskCompletionSource<bool>();
        BeginInvoke(new Action(async()=>{
            activeWork=true;output=writer;
            var timer=new System.Windows.Forms.Timer{Interval=100};
            timer.Tick+=(s,e)=>{
                if(cancel.WaitOne(0)){stop=aborted=true;}
            };
            timer.Start();
            Exception issue=null;
            try{
                if(cancel.WaitOne(0))throw new OperationCanceledException();
                await ExecuteWorkbench(req);
            }catch(Exception e){issue=e;aborted=true;batchId=null;}
            finally{
                timer.Dispose();activeWork=false;output=null;outstanding.Clear();rowStart.Clear();
                if(aborted||broken)Close();
                if(issue!=null)completed.TrySetException(issue);else completed.TrySetResult(true);
            }
        }));
        while(!completed.Task.IsCompleted&&!IsDisposed)System.Threading.Thread.Sleep(20);
        if(!completed.Task.IsCompleted&&!completed.Task.Wait(1000))throw Entry.failure??new InvalidOperationException("已关闭生产页面");
        completed.Task.GetAwaiter().GetResult();
    }
    async Task ExecuteWorkbench(WorkRequest req){
        if(req.origin!=host)throw new InvalidOperationException("当前工作台与生产页面的站点不一致");
        if(req.action!=null&&req.action.StartsWith("glue-",StringComparison.Ordinal)){await ReadGlue(req);return;}
        if(req.action=="login"){
            signingIn=true;
            try{
                for(int i=0;i<120&&!ready&&!broken&&!aborted;i++)await Task.Delay(100);
                if(!ready||broken||aborted)throw new InvalidOperationException();
                await LoginOnPage(req);
                SendWorkbench(new{ready=signedIn});
            }finally{req.password=null;signingIn=false;}
            return;
        }
        if(!req.probe){
            config=new Mes.Fast19.Settings{
                Origin=host,Parallelism=req.parallelism,
                EmployeeId=req.operatorId,EmployeeName=req.operatorName,
                EnableProbe=!String.IsNullOrEmpty(req.operatorId)&&!String.IsNullOrEmpty(req.operatorName)
            }.ValidatedCopy();
        }else if(config.EnableProbe&&(config.EmployeeId!=req.operatorId||config.EmployeeName!=req.operatorName)){
            batchId=null;throw new InvalidOperationException("责任人变化，请重新查询");
        }
        if(loginRequired&&req.probe){batchId=null;SendWorkbench(new{fatal=expiredMessage});return;}
        var codes=ParseCodes(req.barcodes);
        if(codes.Length==0||codes.Length>10000||codes.Length!=req.barcodes.Split('\n').Length)
            throw new InvalidOperationException("条码数量或格式不符");
        outstanding.Clear();outstanding.UnionWith(codes);rowStart.Clear();
        if(!req.probe){
            batchId=null;
            SendWorkbench(new{total=codes.Length,note="正在读取流程卡"});
            for(int i=0;i<300&&!ready&&!broken&&!aborted;i++)await Task.Delay(100);
            if(aborted)throw new OperationCanceledException();
            if(!ready||broken)throw new InvalidOperationException(info.Text);
            if(loginRequired||!signedIn){
                // A late redirect can finish after a workbench login. Check the
                // actual current page, then open the read-only card at most once.
                await CheckSession();
                if(!signedIn){
                    loginRequired=false;
                    web.CoreWebView2.Navigate(host+card);
                    int atLogin=0;
                    for(int i=0;i<130&&!signedIn&&!broken&&!aborted;i++){
                        await Task.Delay(120);
                        if(web.Source!=null&&web.Source.AbsolutePath=="/login"){
                            if(++atLogin>=12){RequireLogin();break;}
                        }else atLogin=0;
                    }
                }
            }
            if(aborted)throw new OperationCanceledException();
            if(loginRequired){SendWorkbench(new{fatal=expiredMessage});return;}
            if(!signedIn||broken)throw new InvalidOperationException("MES 页面未就绪，请检查内网连接。"+info.Text);
            parallel.Value=req.parallelism;
            input.Text=string.Join("\r\n",codes);
            await RunQuery();
            if(currentBatch)batchId=Guid.NewGuid().ToString("N");
        }else{
            if(!signedIn||broken||!currentBatch||!config.EnableProbe||batchId==null||req.batch!=batchId)
                throw new InvalidOperationException("本批查询已失效，请重新查询后勾选实测");
            chosen.Clear();chosen.UnionWith(codes);
            if(!SelectionForProbe().Select(r=>Value(r,0)).SequenceEqual(codes))
                throw new InvalidOperationException("实测范围与查询结果不符，请重新查询");
            await RunProbe();
        }
        if(aborted)throw new OperationCanceledException();
        if(loginRequired){batchId=null;stop=true;info.Text=expiredMessage;}
        foreach(DataGridViewRow row in grid.Rows)PublishRow(row);
        SendWorkbench(new{done=true,batch=batchId,note=info.Text,halt=stop||broken||!signedIn,employee=config.EmployeeId,
            cardMs,routeMs,scanMs,dispatchMs,retries});
    }
    readonly System.Collections.Generic.HashSet<string> outstanding=new System.Collections.Generic.HashSet<string>();
    readonly System.Collections.Generic.Dictionary<string,long> rowStart=new System.Collections.Generic.Dictionary<string,long>();
    void BeginRow(DataGridViewRow row){
        var sn=Value(row,0);
        if(!rowStart.ContainsKey(sn))rowStart[sn]=progressClock.ElapsedMilliseconds;
    }
    void PublishRow(DataGridViewRow row){
        if(output==null||aborted||!activeWork)return;
        var sn=Value(row,0);
        if(!outstanding.Remove(sn))return;
        long at;
        long elapsedMs=rowStart.TryGetValue(sn,out at)?progressClock.ElapsedMilliseconds-at:0;
        string[] record;
        bool found=snapshot.TryGetValue(sn,out record);
        string result=Value(row,4),done=Value(row,2),msg=Value(row,5);
        SendWorkbench(new{
            barcode=sn,process=Value(row,1),completed=done=="是"?(bool?)true:done=="否"?(bool?)false:null,
            nextProcess=Value(row,3),result=result,message=msg,workplace=Value(row,6),source=Value(row,7),
            upperMaterial=Value(row,8),upperName=Value(row,9),upperOrder=Value(row,10),
            route=Value(row,11),processCode=Value(row,12),target=Value(row,13),
            evidence=Convert.ToString(row.Tag),elapsedMs,canMeasure=!loginRequired&&!stop&&Eligible(row,true),
            workOrder=found?record[6]:"",materialCode=found?record[4]:"",
            error=found?"":(msg.Length>0?msg:"未获取流程卡"),
            status=result.StartsWith("✓")?"ScanAccepted":result.StartsWith("✗")?"Rejected":"readOnly"
        });
    }
}
