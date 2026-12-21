using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Linq;
using System.Threading;
using System.Threading.Tasks;
using System.Windows.Forms;
using Mes.Fast19;
using Microsoft.Web.WebView2.WinForms;

internal partial class Desk : Form {
    // These readers never scan. Give each type of list its own browser and serialize its filters.
    sealed class RouteLane {
        public readonly SemaphoreSlim Lock=new SemaphoreSlim(1,1);
        public Task<WebView2> Loading;
        public WebView2 Page;
        public string Previous;
    }
    readonly Dictionary<string,RouteLane> lanes=new Dictionary<string,RouteLane>();
    RouteResolver resolver;
    readonly List<Task> pendingRoutes=new List<Task>();
    int lookupCount,routeCount;
    long routeMs;
    SemaphoreSlim parallelReads;
    readonly Stopwatch routePaint=new Stopwatch();
    readonly Dictionary<string,string> stages=new Dictionary<string,string>();
    int routeTarget;

    async Task<WebView2> LoadRouteView(string mode,RouteLane lane){
        if(!Stations.IsRouteLookup(mode))throw new InvalidOperationException("仅支持反查页面");
        var page=lane.Page;
        if(page==null)page=await NewReader(true);
        if(page==null)throw new InvalidOperationException("未能创建只读页面");
        lane.Page=page;
        await Open(PathFor(mode),page);
        lane.Previous=null;
        return page;
    }
    RouteLane StartView(string mode,int slot=0){
        RouteLane lane;
        string key=mode+slot;
        if(!lanes.TryGetValue(key,out lane))lanes[key]=lane=new RouteLane();
        if(lane.Loading==null)lane.Loading=LoadRouteView(mode,lane);
        return lane;
    }
    int FreeSlot(string mode){
        int limit=mode=="orders"?Math.Min(3,(int)parallel.Value):mode=="parents"?Math.Min(2,(int)parallel.Value):1;
        for(int i=0;i<limit;i++){
            RouteLane existing;
            if(!lanes.TryGetValue(mode+i,out existing)||existing.Lock.CurrentCount>0)return i;
        }
        return -1;
    }
    readonly Dictionary<string,SemaphoreSlim> available=new Dictionary<string,SemaphoreSlim>();
    void DropLane(RouteLane lane){
        if(lane.Page!=null&&!lane.Page.IsDisposed)ReleaseReader(lane.Page);
        lane.Loading=null;lane.Page=null;lane.Previous=null;
    }
    void EnsureReading(){
        if(stop||broken||!signedIn||IsDisposed)throw new OperationCanceledException();
    }
    async Task<string> ReadRoutePage(string mode,string sn,string payload){
        EnsureReading();
        SemaphoreSlim tokens;
        if(!available.TryGetValue(mode,out tokens)){
            int max=mode=="orders"?3:mode=="parents"?2:1;
            available[mode]=tokens=new SemaphoreSlim(Math.Min(max,(int)parallel.Value));
        }
        await tokens.WaitAsync();
        if(stop||broken||!signedIn){tokens.Release();throw new OperationCanceledException();}
        int slot=FreeSlot(mode);
        if(slot<0){tokens.Release();throw new InvalidOperationException("无空闲反查通道");}
        var lane=StartView(mode,slot);
        await lane.Lock.WaitAsync();
        try{
            EnsureReading();
            await parallelReads.WaitAsync();
            try{
                EnsureReading();
                var number=++lookupCount;
                var stage=mode=="parents"?"上级 BOM":mode=="orders"?"工单与子件":mode=="route"?"工艺路线":mode=="defaultRoute"?"物料默认路线":"工序与工位";
                stages[mode+slot]=stage;
                info.Text="第 "+number+" 次反查   "+sn+"    "+stage;
                var page=await lane.Loading;
                EnsureReading();
                // Reload before repeating an identical filter or switching between name and code.
                if(lane.Previous!=null&&(lane.Previous==payload||
                    lane.Previous.Contains("\"byName\":true")!=payload.Contains("\"byName\":true")||
                    (mode=="route"&&IsRouteCode(lane.Previous)!=IsRouteCode(payload)))){
                    page=await LoadRouteView(mode,lane);
                    EnsureReading();
                }
                lane.Previous=payload;
                try{
                    return await new MesPage(page.CoreWebView2,config).ReadRouteDataAsync(mode,sn,payload);
                }catch(Exception ex){
                    if(mode!="workplace"||!(ex is TimeoutException||ex.Message.Contains("超时")||ex.Message.Contains("未确认列表刷新")))throw;
                }
                    EnsureReading();
                    DropLane(lane);
                    lane.Loading=LoadRouteView(mode,lane);
                    page=await lane.Loading;
                    EnsureReading();
                    lane.Previous=payload;
                    return await new MesPage(page.CoreWebView2,config).ReadRouteDataAsync(mode,sn,payload);
            }catch{
                DropLane(lane);
                throw;
            }finally{stages.Remove(mode+slot);parallelReads.Release();}
        }finally{lane.Lock.Release();tokens.Release();}
    }
    bool IsRouteCode(string payload){
        return System.Text.RegularExpressions.Regex.IsMatch(json.Deserialize<Dictionary<string,object>>(payload)["key"].ToString(),@"^[A-Za-z0-9_.-]+$");
    }
    void QueueRoute(DataGridViewRow row,string[] record){
        var current=new FlowCard(host,record[8],record);
        routeTarget++;
        pendingRoutes.Add(ResolveRow(row,current));
    }
    async Task ResolveRow(DataGridViewRow row,FlowCard current){

        row.Tag+="\n当前工单 "+current.WorkOrder+" · 物料 "+current.Material+" · "+current.Context.route;
        try{
            if(!string.IsNullOrEmpty(current.Context.action)){
                row.Cells[7].Value="反查中";
                row.Cells[5].Value="核对上阶物料、工单及路线，未扫码";
            }
            var result=await resolver.ResolveAsync(current);
            if(!stop){
                ApplyStep(row,result);
                if(current.Completed==true){
                    if(result.Projected)MarkProjected(row,current,result);
                    else if(result.Options.Length!=0)MarkReady(row,current);
                }
            }
            else if(Convert.ToString(row.Cells[7].Value)=="反查中")row.Cells[7].Value="已停止";
        }catch(OperationCanceledException){
            row.Cells[7].Value="已停止";
        }catch(Exception e){
            row.Tag+="\n反查提示 "+e.Message;
            if(!string.IsNullOrEmpty(current.Context.action)){
                row.Cells[7].Value="反查待核实";
                row.Cells[4].Value="未扫码";
                row.Cells[5].Value=e.Message;
            }else{
                row.Cells[4].Value="待核实";row.Cells[5].Value=e.Message;
                    row.Cells[6].Value="工位待核实";
                row.Cells[7].Value=current.Context.source;
            }
            if(broken||!signedIn)stop=true;
        }finally{
            // A failed next-route lookup must not block a known, unfinished current station.
            if(!stop&&current.Completed!=true)MarkReady(row,current);
            processed++;
            routeCount++;
            if(!stop)PublishRow(row);
            if(grid.CurrentRow==row)Details();
            UpdateProgress();
            if(routePaint.ElapsedMilliseconds>=160&&!stop&&loaded==grid.Rows.Count){
                routePaint.Restart();
                summary.Text="已查 "+loaded+" 条    路线已处理 "+routeCount+" / "+routeTarget+"    反查 "+lookupCount+" 次";
            }
        }
    }
    async Task ReadAndResolve(Dictionary<string,string[]> data){
        lookupCount=routeCount=routeTarget=0;
        routePaint.Restart();
        parallelReads=new SemaphoreSlim(Math.Min(4,(int)parallel.Value));
        resolver=new RouteResolver(ReadRoutePage);
        Exception failure=null;
        try{await BatchCards(data);}
        catch(Exception e){stop=true;failure=e;}
        var tail=Stopwatch.StartNew();
        var ticker=new System.Windows.Forms.Timer{Interval=400};
        ticker.Tick+=(sender,args)=>{
            if(stop||stages.Count==0)return;
            summary.Text="已查 "+loaded+" 条    路线已处理 "+routeCount+" / "+routeTarget+"    已用时 "+Seconds(tail.ElapsedMilliseconds+cardMs);
            info.Text="正在查询  "+string.Join("    ",stages.Values.GroupBy(x=>x).Select(g=>g.Key+" × "+g.Count()))+"    已返回的条码可直接查看";
        };
        routePaint.Restart();
        ticker.Start();
        try{await Task.WhenAll(pendingRoutes);}
        catch(Exception e){if(failure==null)failure=e;}
        ticker.Stop();ticker.Dispose();
        foreach(var lane in lanes.Values){
            try{if(lane.Loading!=null)await lane.Loading;}catch{}
            DropLane(lane);lane.Lock.Dispose();
        }
        pendingRoutes.Clear();lanes.Clear();
        foreach(var token in available.Values)token.Dispose();
        available.Clear();
        parallelReads.Dispose();
        resolver=null;
        routeMs=tail.ElapsedMilliseconds;
        if(failure!=null)throw failure;
    }
}
