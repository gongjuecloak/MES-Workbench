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
    bool probeActive;
    static bool IsNoRelation(string text){return text.StartsWith("[无模具关系]",StringComparison.Ordinal);}
    static bool Untouched(string state){
        return state=="待查询"||state=="排队重试"||state=="排队待处理"||state=="查模具关系中"||
            state=="查询派工"||state=="准备扫码"||state.StartsWith("已匹配 ");
    }
    async Task<string[]> Verify(string mode,string sn,string target,DataGridViewRow row){
        var options=mode=="mold"?json.Deserialize<string[]>(target):new[]{
            target
        };
        var errors=new List<string>();
        foreach(var option in options){
            if(stop)throw new OperationCanceledException();
            if(mode=="mold"){
                row.Cells[4].Value="试模 "+option;
                row.Tag+="\n本次校验模具 "+option;
            }
            try{
                return await Query(mode,sn,option);
            }
            catch(Exception e){
                if(stop||broken||!signedIn)throw;
                if(mode=="mold"&&e.Message.StartsWith("[模具拒绝]")){
                    errors.Add(option+" "+e.Message);
                    row.Tag+="\n"+e.Message;
                }
                else{
                    if((mode!="recv"&&mode!="move")||!e.Message.StartsWith(transient))throw;
                    Retry(row,e.Message);
                }
            }
            if(mode=="mold"){
                if(errors.Count<options.Length)await Open(mold);
                continue;
            }
            await Open(PathFor(mode));
            if(stop)throw new OperationCanceledException();
            return await Query(mode,sn,option);
        }
        throw new Exception("候选模具均未通过，产品未扫码。"+string.Join(" / ",errors));
    }
    async Task ProbeRows(Dictionary<string,string[]> data,List<DataGridViewRow> testRows){
        var molds=new Dictionary<string,string>();
        int n=0;
            var dispatchRows=testRows.Where(r=>TargetName(r)=="品检接收").ToList();
            testRows=testRows.Where(r=>TargetName(r)!="品检接收").ToList();
            var dispatchPage=dispatchRows.Count>0?readers.FirstOrDefault():null;
            foreach(var spare in readers.ToArray())if(spare!=dispatchPage)ReleaseReader(spare);
            Task dispatchTask=null;
            if(!stop&&dispatchRows.Count>0){
                if(dispatchPage==null)await BatchDispatch(web,dispatchRows,data);
                else dispatchTask=BatchDispatch(dispatchPage,dispatchRows,data);
            }
            Exception scanError=null;
            var scanTimer=System.Diagnostics.Stopwatch.StartNew();
            try{
                var pairs=new Dictionary<string,string[]>();
                var missing=new Dictionary<string,string>();
                bool fresh=true;
                foreach(var r in testRows.Where(x=>TargetName(x)=="入模成型")){
                    if(stop)break;
                    BeginRow(r);
                    var sn=(string)r.Cells[0].Value;
                    try{
                        var ar=data[sn];
                        string empty;
                        if(missing.TryGetValue(ar[4],out empty)){
                            r.Cells[4].Value="无模具关系";
                            r.Cells[5].Value=empty;
                            r.Tag+="\n同批次、同物料的 MES 筛选结果为 0 条";
                            PublishRow(r);
                            continue;
                        }
                        string key=ar[4]+"|"+ar[5];
                        string[] found;
                        if(!pairs.TryGetValue(key,out found)){
                            info.Text="核对模具产品关系  "+sn+"  "+ar[4];
                            r.Cells[4].Value="查模具关系中";
                            if(fresh){await Open(rel);fresh=false;}
                            if(stop)break;
                            found=await ReadOnlyQuery("lookup",ar[4],ar[5],web,r);
                            pairs[key]=found;
                        }
                        molds[sn]=found[0];
                        r.Cells[4].Value="已匹配 "+json.Deserialize<string[]>(found[0]).Length+" 个模具";
                        r.Tag+="\n"+found[1];
                    }
                    catch(Exception e){
                        bool empty=IsNoRelation(e.Message);
                        if(empty)missing[data[sn][4]]=e.Message;
                        fresh=!empty;
                        r.Cells[4].Value=empty?"无模具关系":"模具核对受阻";
                        r.Cells[5].Value=e.Message;
                        PublishRow(r);
                        if(broken||web.Source.AbsolutePath.Contains("login"))throw;
                    }
                }

                n=0;
                foreach(var group in testRows.GroupBy(TargetName)){
                    if(stop)break;
                    string target=group.Key,mode=Stations.ModeFor(target);
                    bool reopen=true;
                    string stationError=null;
                    foreach(var row in group){
                        if(stop)break;
                        string sn=(string)row.Cells[0].Value;
                        info.Text=(mode=="dispatch"?"查询派工 ":"实测 ")+target+"  "+(++n)+" / "+testRows.Count+"    "+sn;
                        BeginRow(row);
                        if(stationError!=null){
                            row.Cells[4].Value=waiting;
                            row.Cells[5].Value="同站暂停，未扫码 · "+stationError;
                            processed++;
                            if(!stop)PublishRow(row);
                            UpdateProgress();
                            continue;
                        }
                        if(mode=="mold"&&!molds.ContainsKey(sn)){
                            processed++;
                            if(!stop)PublishRow(row);
                            UpdateProgress();
                            continue;
                        }
                        var watch=System.Diagnostics.Stopwatch.StartNew();
                        string phase="打开工序页面";
                        try{
                            row.Cells[4].Value=mode=="dispatch"?"查询派工":"准备扫码";
                            if(reopen){
                                await Open(PathFor(mode));
                            }
                            if(stop)break;
                            reopen=mode=="report";
                            phase=target+(mode=="dispatch"?"派工查询":"扫码验证");
                            row.Cells[4].Value=phase;
                            bool display=mode=="recv"||mode=="move";
                            if(display){
                                web.Focus();
                                info.Text="正在核对责任人及扫码，请勿点击提交  "+sn;
                            }
                            var a=await Verify(mode,sn,mode=="mold"?molds[sn]:target,row);
                            if(a[2].Contains("[需刷新]"))reopen=true;
                            row.Cells[4].Value=ResultLabel(a);
                            row.Cells[4].Style.ForeColor=a[0]=="是"?teal:Color.Firebrick;
                            row.Tag+="\n实测（含切站） "+watch.ElapsedMilliseconds+" ms  ·  "+target+"  "+a[2];
                            row.Cells[5].Value=ResultHint(a);
                        }
                        catch(Exception ex){
                            reopen=true;
                            string issue=ex.Message+"  ·  "+watch.ElapsedMilliseconds+" ms";
                            if((mode=="recv"||mode=="move")&&ex.Message.StartsWith("[待提交明细]")){
                                stationError=ex.Message;
                                row.Cells[4].Value=waiting;
                                row.Cells[5].Value=stationError;
                            }
                            else if((mode=="recv"||mode=="move")&&ex.Message.StartsWith(transient)&&signedIn&&!broken&&!stop){
                                stationError=ex.Message.Substring(transient.Length).Trim();
                                row.Cells[4].Value=waiting;
                                row.Cells[5].Value=stationError+" · 重开一次仍未就绪，未扫码 · "+watch.ElapsedMilliseconds+" ms";
                            }
                            else{
                                row.Cells[4].Value=issue.Contains("未取得新的页面回应")||issue.Contains("未返回结果")?"反馈未确认":"实测受阻";
                                row.Cells[5].Value=phase+" · "+issue;
                            }
                            if(mode=="mold"&&(issue.Contains("未取得新的页面回应")||issue.Contains("未返回结果")||
                                issue.Contains("站点发生变化")||issue.Contains("页面不可见")||issue.Contains("未清空")||
                                issue.Contains("结果未确认")||issue.Contains("MES 页面未就绪")||issue.Contains("未判定"))){
                                stationError="入模页面反馈异常，请核对前一条 "+sn+" · "+issue;
                            }
                            if(broken||issue.Contains("已提交")||issue.Contains("倒计时")||web.Source.AbsolutePath.Contains("login"))throw;
                        }
                        finally{
                            processed++;
                            if(!stop)PublishRow(row);
                            UpdateProgress();
                        }
                    }
                }
            }
            catch(Exception error){
                stop=true;
                scanError=error;
            }
            {
                scanMs=scanTimer.ElapsedMilliseconds;
                if(dispatchTask!=null){
                    if(!dispatchTask.IsCompleted&&!stop)info.Text="正在等待派工查询结果…";
                    await dispatchTask;
                }
                if(scanError!=null)throw scanError;
            }
    }
}
