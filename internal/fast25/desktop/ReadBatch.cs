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
    int loaded,processed,workerCount,taskLookups,retries;
    readonly Queue<DataGridViewRow> retryQueue=new Queue<DataGridViewRow>();
    readonly Dictionary<string,int> attempts=new Dictionary<string,int>();
    void Retry(DataGridViewRow row,string why){
        retries++;
        row.Tag+="\n"+why;
        row.Cells[4].Value="排队重试";
        info.Text="自动重试 "+row.Cells[0].Value;
    }
    async Task<string[]> ReadOnlyQuery(string mode,string sn,string arg,WebView2 page,DataGridViewRow row){
        if(mode!="lookup"&&mode!="dispatch")throw new InvalidOperationException();
        for(int i=0;;i++){
            try{
                return await Query(mode,sn,arg,page);
            }
            catch(Exception e){
                if(i>0||stop||broken||!signedIn||IsNoRelation(e.Message)||e.Message.Contains("指定模具")||e.Message.Contains("未提供可用工单")||e.Message.Contains("关系状态为")||e.Message.Contains("物料编码缺失"))throw;
                Retry(row,mode+" 首次查询 "+e.Message);
            }
            await Open(PathFor(mode),page);
            if(stop)throw new OperationCanceledException();
        }
    }
    long cardMs,dispatchMs,scanMs;

    static string Seconds(long ms){
        return (ms/1000.0).ToString("0.0")+" 秒";
    }
    long lastPaint;
    readonly System.Diagnostics.Stopwatch progressClock=System.Diagnostics.Stopwatch.StartNew();
    void UpdateProgress(){
        long now=progressClock.ElapsedMilliseconds;
        if(now-lastPaint<100&&loaded+processed<meter.Maximum)return;
        lastPaint=now;
        meter.Value=Math.Min(meter.Maximum-1,loaded+processed);
        summary.Text=probeActive?"实测进度    "+processed+" / "+meter.Maximum+"     ·     重试 "+retries+" 次":"已查 "+loaded+" / "+grid.Rows.Count+"     ·     已处理 "+processed+"     ·     重试 "+retries+" 次";
        if(output!=null)SendWorkbench(new{total=meter.Maximum,progress=meter.Value,note=summary.Text});
    }
    async Task ReadCards(Queue<DataGridViewRow> pending,Dictionary<string,string[]> data,WebView2 view){
        var page=view??await NewReader();
        if(page==null)return;
        DataGridViewRow inFlight=null;
        try{
            if(stop||pending.Count==0)return;
            // Reuse a ready card, but never trust a previously displayed SN.
            bool usable=page.Source!=null&&page.Source.AbsolutePath==card&&await page.ExecuteScriptAsync(
                "location.origin==="+json.Serialize(host)+"&&!!document.querySelector('input[placeholder*=批次号码查询]')&&!window.__oldDoc")=="true";
            if(!usable)await Open(card,page);
            if(stop||pending.Count==0)return;
            workerCount++;
            while(!stop&&pending.Count>0){
                var row=inFlight=pending.Dequeue();
                BeginRow(row);
                var sn=(string)row.Cells[0].Value;
                int previous;
                attempts.TryGetValue(sn,out previous);
                attempts[sn]=previous+1;
                row.Cells[1].Value=previous==0?"查询中":"重试 "+previous+"/2";
                try{
                    var timer=System.Diagnostics.Stopwatch.StartNew();
                    if(usable && await page.ExecuteScriptAsync("Array.from(document.querySelectorAll('h2')).some(x=>x.innerText.trim()==="+json.Serialize(sn)+")")=="true")
                        await Open(card,page);
                    usable=false;
                    var a=await Query("card",sn,"detail",page);
                    if(a.Length!=10||a[8]!=sn)throw new Exception("流程卡条码不一致，已拦截");
                    Fill(row,a);
                    data[sn]=a;
                    row.Tag+="  ·  流程卡 "+timer.ElapsedMilliseconds+" ms";
                    row.Cells[4].Value="核对中";
                    row.Cells[5].Value="核对工艺路线";
                }
                catch(Exception e){
                    if(!stop&&!broken&&signedIn&&previous<2){
                        Retry(row,"流程卡第 "+(previous+1)+" 次失败 · "+e.Message);
                        retryQueue.Enqueue(row);
                        inFlight=null;
                        if(e is TimeoutException&&page!=web){workerCount--;ReleaseReader(page);return;}
                    }
                    else{
                        row.Cells[1].Value="查询失败";
                        row.Cells[4].Value="查询失败";
                        row.Cells[5].Value=e.Message;
                        if(broken||!signedIn){
                            stop=true;
                            throw;
                        }
                    }
                }
                if(inFlight==null){
                    if(pending.Count>0){
                        try{
                            await Open(card,page);
                        }
                        catch(Exception openError){
                            if(page==web)throw;
                            row.Tag+="\n通道恢复失败 "+openError.Message;
                            workerCount--;
                            ReleaseReader(page);
                            return;
                        }
                    }
                    continue;
                }
                inFlight=null;
                loaded++;
                if(!data.ContainsKey(sn)){processed++;PublishRow(row);}
                else if(!stop)QueueRoute(row,data[sn]);
                if(!stop&&progressClock.ElapsedMilliseconds-lastPaint>=100)info.Text="流程卡  "+loaded+" / "+grid.Rows.Count+"    "+sn;
                UpdateProgress();
            }
        }
        catch{
            if(page==web){
                stop=true;
                throw;
            }
            if(inFlight!=null)pending.Enqueue(inFlight);
            ReleaseReader(page);
        }
    }
    async Task BatchCards(Dictionary<string,string[]> data){
        var clock=System.Diagnostics.Stopwatch.StartNew();
        retryQueue.Clear();
        attempts.Clear();
        retries=0;
        var queue=new Queue<DataGridViewRow>();
        foreach(DataGridViewRow row in grid.Rows){
            if(Convert.ToString(row.Cells[4].Value)!="待查询")continue;
            string sn=(string)row.Cells[0].Value;
            if(!System.Text.RegularExpressions.Regex.IsMatch(sn,@"^[A-Z0-9][A-Z0-9._-]{5,60}$")||sn.StartsWith("EMP")){
                row.Cells[1].Value="格式错误";
                row.Cells[4].Value="未扫码";
                row.Cells[5].Value="条码格式不符";
                loaded++;
                processed++;
                PublishRow(row);
            }
            else queue.Enqueue(row);
        }
        var count=Math.Min(queue.Count,(int)parallel.Value);
        var jobs=new List<Task>();
        info.Text="正在读取 MES 流程卡…";
        var warm=readers.Where(p=>!p.IsDisposed&&p.Source!=null&&p.Source.AbsolutePath==card).Take(Math.Max(0,count-1)).ToArray();
        for(int i=0;i<count;i++)jobs.Add(ReadCards(queue,data,i==0?web:i<=warm.Length?warm[i-1]:null));
        var allCards=Task.WhenAll(jobs);
        await allCards;
        cardMs=clock.ElapsedMilliseconds;
        while(!stop&&(queue.Count>0||retryQueue.Count>0)){
            while(retryQueue.Count>0)queue.Enqueue(retryQueue.Dequeue());
            info.Text="复查尚未读到的流程卡  "+queue.Count+" 条";
            workerCount=0;
            int countAgain=Math.Min(queue.Count,Math.Min(3,(int)parallel.Value));
            var retryJobs=new List<Task>();
            var standby=readers.Take(countAgain-1).ToArray();
            retryJobs.Add(ReadCards(queue,data,web));
            foreach(var reader in standby)retryJobs.Add(ReadCards(queue,data,reader));
            await Task.WhenAll(retryJobs);
            cardMs=clock.ElapsedMilliseconds;
        }
        UpdateProgress();
    }
    async Task BatchDispatch(WebView2 page,List<DataGridViewRow> rows,Dictionary<string,string[]> data){
        var clock=System.Diagnostics.Stopwatch.StartNew();
        var cache=new Dictionary<string,string[]>();
        bool reopen=true;
        foreach(var row in rows){
            if(stop)break;
            var sn=(string)row.Cells[0].Value;
            string key=json.Serialize(new[]{data[sn][6],data[sn][7]});
            string[] result;
            BeginRow(row);
            row.Cells[4].Value="查询派工";
            try{
                if(!cache.TryGetValue(key,out result)){
                    if(reopen){
                        await Open(PathFor("dispatch"),page);
                        reopen=false;
                    }
                    if(stop)break;
                    taskLookups++;
                    result=await ReadOnlyQuery("dispatch",sn,key,page,row);
                    cache.Add(key,result);
                }
                row.Cells[4].Value=result[0];
                row.Tag+="\n"+result[2];
                row.Cells[5].Value=result[1];
            }
            catch(Exception e){
                reopen=true;
                row.Cells[4].Value="派工查询受阻";
                row.Cells[5].Value=e.Message;
                if(broken||!signedIn)stop=true;
            }
            processed++;
            PublishRow(row);
            UpdateProgress();
        }
        dispatchMs=clock.ElapsedMilliseconds;
    }

    void Fill(DataGridViewRow row,string[] r){
        row.Cells[1].Value=r[0];
        row.Cells[2].Value=r[1];
        row.Cells[3].Value=r[2];
        row.Tag=Convert.ToString(row.Tag)+"\n"+r[3];
    }

}
