using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Linq;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Windows.Forms;
using Mes.Fast19;
internal partial class Desk {
    const string ReadyToTest="待实测";
    const int TargetColumn=13;
    static string TargetName(DataGridViewRow row){return Stations.Clean(Value(row,TargetColumn));}
    static string TargetDescription(DataGridViewRow row){
        if(TargetName(row).Length==0)return "无明确实测目标";
        return (Value(row,2)=="否"?"测当前工序  ":"测下道工序  ")+Value(row,TargetColumn);
    }
    readonly Dictionary<string,string[]> snapshot=new Dictionary<string,string[]>();
    // Keep the MES card intact. A resolved target is only valid for this query and barcode.
    readonly Dictionary<string,NextStep> projected=new Dictionary<string,NextStep>();
    void MarkProjected(DataGridViewRow row,FlowCard card,RouteResolution result){
        if(!result.Projected||result.Status!="预计下一工序"||result.Options.Length!=1||
            card.Context==null||card.Context.action!="ascend"||card.Completed!=true||card.Barcode!=Value(row,0))return;
        var step=result.Options[0];
        string name=Stations.Clean(Value(row,3)),known;
        row.Cells[TargetColumn].Value=Value(row,3);
        string mode=Stations.ModeFor(name);
        string reason=null;
        if(!config.EnableProbe)reason="当前配置仅允许查询";
        else if(mode==null)reason="该预计工序尚未配置实测";
        else if(string.IsNullOrWhiteSpace(step.Material)||string.IsNullOrWhiteSpace(step.Route)||
                !Regex.IsMatch(step.ProcessCode??"",@"^PROC-\d+$")||
                (Stations.ProcessCodes.TryGetValue(name,out known)&&known!=step.ProcessCode))reason="预计工序编码或路线与站点不匹配";
        else if(string.IsNullOrWhiteSpace(step.Order)&&mode!="inspect")reason="缺少有效上阶工单";
        if(reason!=null){row.Cells[5].Value=reason+" · "+Value(row,5);return;}
        projected[card.Barcode]=step;
        row.Cells[4].Value=ReadyToTest;
        row.Cells[5].Value=string.IsNullOrWhiteSpace(step.Order)?result.Message+" · 按默认路线试扫":step.Order;
    }
    Dictionary<string,string[]> ProbeData(List<DataGridViewRow> rows){
        var data=new Dictionary<string,string[]>();
        foreach(var row in rows){
            string sn=Value(row,0);
            var a=data[sn]=(string[])snapshot[sn].Clone();
            a[2]=TargetName(row);
            NextStep step;
            if(projected.TryGetValue(sn,out step)){
                a[4]=step.Material;a[5]="";a[6]=step.Order;a[7]="";
            }
        }
        return data;
    }
    readonly HashSet<string> availableCodes=new HashSet<string>(),chosen=new HashSet<string>(),activeCodes=new HashSet<string>();
    readonly Dictionary<string,string> activeTargets=new Dictionary<string,string>();
    bool currentBatch,exporting;
    static string Value(DataGridViewRow row,int i){return Convert.ToString(row.Cells[i].Value)??"";}
    static string[] ParseCodes(string text){
        return Regex.Split(text.Trim().ToUpperInvariant(),@"[\s,，、;；\\|]+")
            .Where(s=>s.Length>0&&s!="条码"&&s!="产品序列号").Distinct().ToArray();
    }
    void MarkReady(DataGridViewRow row,FlowCard card){
        string reason=null;
        row.Cells[TargetColumn].Value="";
        bool current=card.Completed==false;
        if(!card.Completed.HasValue)reason="当前状态未确认，未选择实测工序";
        else if(current){
            if(string.IsNullOrWhiteSpace(card.Current)||card.Current=="已生成（尚未开工）"||Regex.IsMatch(card.Current,"待核实|待确认|未确认|候选"))
                reason="流程卡未明确当前工序";
            else row.Cells[TargetColumn].Value=card.Current;
        }else if(card.Context==null||!string.IsNullOrEmpty(card.Context.action)||Regex.IsMatch(card.Next,"待核实|待确认|未确认|候选|预计"))reason="下一站尚未确认";
        else row.Cells[TargetColumn].Value=card.Next;
        var mode=Stations.ModeFor(TargetName(row));
        if(reason==null&&mode==null)reason=(current?"当前工序":"下道工序")+"尚未配置实测";
        if(reason==null&&!config.EnableProbe)reason="当前配置仅允许查询";
        row.Cells[4].Value=reason==null?ReadyToTest:"未扫码";
        row.Cells[5].Value=reason??(mode=="dispatch"?"实测时核对同工单派工任务":"");
    }
    bool Eligible(DataGridViewRow row,bool streaming=false){
        var code=Value(row,0);
        string[] card;
        if(!config.EnableProbe||(!streaming&&!currentBatch)||!snapshot.TryGetValue(code,out card)||card.Length!=10)return false;
        if(Value(row,4)!=ReadyToTest&&Value(row,4)!=waiting)return false;
        if(card[8]!=code||card[1]!=Value(row,2)||Value(row,1)!=card[0]||Stations.ModeFor(TargetName(row))==null)return false;
        if(card[1]=="否")return Value(row,TargetColumn)==card[0]&&!projected.ContainsKey(code);
        if(card[1]!="是"||Value(row,TargetColumn)!=Value(row,3))return false;
        var ctx=json.Deserialize<RouteContext>(card[9]);
        NextStep s;
        if(projected.TryGetValue(code,out s)){
            return ctx!=null&&ctx.action=="ascend"&&Value(row,7)=="预计下一工序"&&
                Value(row,3)==s.Process.Split('(','（')[0].Trim()&&Value(row,8)==s.Material&&
                Value(row,10)==s.Order&&Value(row,11)==s.Route&&Value(row,12)==s.ProcessCode;
        }
        return Value(row,3)==card[2]&&ctx!=null&&string.IsNullOrEmpty(ctx.action)&&!Regex.IsMatch(Value(row,7),"预计|候选|待核实|反查中|已停止");
    }
    void InvalidateSnapshot(){
        currentBatch=false;availableCodes.Clear();chosen.Clear();snapshot.Clear();projected.Clear();
        grid.Invalidate();
    }
    void RefreshChoices(bool all){
        availableCodes.Clear();
        foreach(DataGridViewRow r in grid.Rows)if(Eligible(r))availableCodes.Add(Value(r,0));
        if(all)chosen.UnionWith(availableCodes);
        chosen.IntersectWith(availableCodes);
        grid.Invalidate();UpdateButtons();
    }
    void ChangeCheck(int index){
        if(busy||!currentBatch)return;
        if(index<0){
            if(chosen.Count==availableCodes.Count)chosen.Clear();else chosen.UnionWith(availableCodes);
        }else{
            var code=Value(grid.Rows[index],0);
            if(!availableCodes.Contains(code))return;
            if(!chosen.Add(code))chosen.Remove(code);
        }
        grid.Invalidate();UpdateButtons();
    }
    void UpdateButtons(){
        bool online=ready&&signedIn&&!broken;
        go.Enabled=online&&!busy;
        probe.Enabled=online&&!busy&&config.EnableProbe&&currentBatch&&chosen.Count>0;
        probe.Text="实测"+(chosen.Count==0?"":"  "+chosen.Count);
        cancel.Enabled=busy&&!stop;
        parallel.Enabled=!busy;
        input.ReadOnly=busy;
        clear.Enabled=!busy&&input.TextLength>0;
        save.Enabled=excel.Enabled=!exporting&&grid.Rows.Count>0;
        session.Text=online?"已登录"+(config.EnableProbe?"   "+config.EmployeeId:"   只读"):broken?"连接中断":"连接中";
        session.ForeColor=online?teal:slate;
        statusDot.Invalidate();
        countLabel.Text="共 "+grid.Rows.Count+" 条";
        empty.Visible=grid.Rows.Count==0;
        pickHint.Text=!config.EnableProbe?"当前配置仅允许查询":!currentBatch?"查询后勾选需要实测的条码":
            availableCodes.Count>0?"已选 "+chosen.Count+" / "+availableCodes.Count+" 条待实测记录":"暂无待实测条码";
        probe.Invalidate();
    }
    void StartBatch(bool testing,int count){
        probeActive=testing;busy=true;stop=false;
        loaded=processed=workerCount=taskLookups=retries=0;
        cardMs=routeMs=scanMs=dispatchMs=0;
        meter.Value=0;meter.Maximum=Math.Max(1,count*(testing?1:2));

        UpdateButtons();
    }
    void EndBatch(){
        int kept=0;
        foreach(var p in readers.ToArray()){
            if(stop||broken||!signedIn||probeActive||p.IsDisposed||p.Source==null||p.Source.AbsolutePath!=card||++kept>5)
                ReleaseReader(p);
        }
        bool afterProbe=probeActive;
        activeCodes.Clear();activeTargets.Clear();
        busy=false;probeActive=false;
        if(!stop)meter.Value=meter.Maximum;
        RefreshChoices(!afterProbe);
        var rows=grid.Rows.Cast<DataGridViewRow>().ToList();
        int ok=rows.Count(x=>Value(x,4).StartsWith("✓")),no=rows.Count(x=>Value(x,4).StartsWith("✗"));
        int guessed=rows.Count(x=>Value(x,7)=="预计下一工序");
        int candidates=rows.Count(x=>Value(x,7)=="多个候选");
        summary.Text="待实测  "+availableCodes.Count+"      通过  "+ok+"      不可  "+no+"      预计  "+guessed+"      多候选  "+candidates;
        Details();
    }
    async Task RunQuery(){
        if(busy||broken||!signedIn||!ready)return;
        var list=ParseCodes(input.Text);
        if(list.Length==0){info.Text="请先输入条码";input.Focus();return;}
        InvalidateSnapshot();StartBatch(false,list.Length);
        summary.Text="正在查询 "+list.Length+" 条";
        var watch=Stopwatch.StartNew();
        string issue="";
        try{
            grid.SuspendLayout();
            try{
                grid.Rows.Clear();
                grid.Rows.AddRange(list.Select(NewResultRow).ToArray());
            }finally{grid.ResumeLayout();}
            UpdateButtons();
            await ReadAndResolve(snapshot);
            currentBatch=!stop&&signedIn&&!broken;
        }catch(Exception ex){stop=true;issue=ex.Message;}
        finally{
            foreach(DataGridViewRow row in grid.Rows){
                if(!currentBatch&&Value(row,4)==ReadyToTest){row.Cells[4].Value="未扫码";row.Cells[5].Value="本批未完成，请重新查询";}
                if(new[]{"待查询","排队重试","核对中"}.Contains(Value(row,4))){
                    row.Cells[4].Value="已停止";row.Cells[5].Value="查询未完成";
                }
                if(Value(row,1)=="待查询"||Value(row,1)=="查询中")row.Cells[1].Value="已停止";
            }
            EndBatch();
            info.Text=stop?"查询已停止，重新查询后可实测。 "+issue:
                "查询完成    "+snapshot.Count+" / "+list.Length+" 条    ·    "+Seconds(watch.ElapsedMilliseconds)+"    ·    未执行实测";
            input.Focus();input.SelectAll();
        }
    }
    List<DataGridViewRow> SelectionForProbe(){
        return grid.Rows.Cast<DataGridViewRow>().Where(r=>chosen.Contains(Value(r,0))&&Eligible(r)).ToList();
    }
    async Task RunProbe(){
        if(busy||broken||!currentBatch||!ready||!signedIn||!config.EnableProbe)return;
        var rows=SelectionForProbe();
        if(rows.Count==0){info.Text="请勾选待实测条码";return;}
        StartBatch(true,rows.Count);
        var clock=Stopwatch.StartNew();
        string issue="";
        try{
            foreach(var row in rows){
                activeCodes.Add(Value(row,0));
                activeTargets.Add(Value(row,0),TargetName(row));
                row.Tag+="\n"+TargetDescription(row)+"  "+DateTime.Now.ToString("HH:mm:ss")+"  "+Value(row,5);
                row.Cells[4].Value="排队待处理";row.Cells[5].Value="";
            }
            summary.Text="正在实测 "+rows.Count+" 条";
            await ProbeRows(ProbeData(rows),rows);
        }catch(Exception e){stop=true;issue=e.Message;}
        finally{
            foreach(var r in rows){
                string state=Value(r,4);
                if(Untouched(state)||state=="排队重试"){
                    r.Cells[4].Value=waiting;
                    r.Cells[5].Value="尚未发送产品条码，可再次选择";
                }else if(Value(r,5).Length==0&&!state.StartsWith("✓")){
                    r.Cells[4].Value="反馈未确认";r.Cells[5].Value="反馈不完整，请先核对 MES 记录";
                }
            }
            EndBatch();
            info.Text=(stop?"实测已停止  "+issue:"实测结束    本次 "+rows.Count+" 条")+"    ·    "+Seconds(clock.ElapsedMilliseconds)+"    ·    未点击生产提交";
            input.Focus();
        }
    }
}
