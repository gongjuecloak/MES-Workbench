using System;
using System.Collections.Generic;
using System.Linq;
using System.Text.RegularExpressions;
using System.Threading.Tasks;
using System.Web.Script.Serialization;

namespace Mes.Fast19 {
    public sealed class RouteContext {
        public string source,kind,spec,sale,route,station,action,repair;
    }
    public sealed class NextStep {
        public string Material="", MaterialName="", Order="", Route="", Process="", ProcessCode="", Workplace="", Note="";
        public string Describe(){
            return string.Join(" · ",new[]{Material+" "+MaterialName,Order,Route,ProcessCode+" "+Process,Workplace,Note}.Where(x=>!string.IsNullOrWhiteSpace(x)));
        }
    }
    public sealed class RouteResolution {
        public string Status="",Message="";
        public NextStep[] Options=new NextStep[0];
        public bool Projected;
    }
    // One resolver per batch. Navigation is owned by the caller and limited to read-only modes.
    public sealed class RouteResolver {
        public sealed class Parent {public string material,name,bom,version;}
        public sealed class Order {public string id,material,name,sale,origin,spec,route,routeName; public string[] parts;}
        public sealed class OrderSet {public Order[] orders;public int count;}
        public sealed class Material {public string name,route,spec;}
        public sealed class Step {public string name,code,station,center;}
        public sealed class Route {public string code,name;public Step[] steps;}
        sealed class Option {public Parent Parent;public Order Order;public Material Default;public int Rank;}
        // Pending lookups and completed data belong to this batch only.
        readonly Dictionary<string,Task<string>> cache=new Dictionary<string,Task<string>>();
        readonly Func<string,string,string,Task<string>> lookup;
        readonly JavaScriptSerializer json=new JavaScriptSerializer();
        public RouteResolver(Func<string,string,string,Task<string>> read){
            if(read==null)throw new ArgumentNullException("read");
            lookup=read;
        }
        static bool Valid(string s){return !string.IsNullOrWhiteSpace(s)&&!Regex.IsMatch(s,@"^[-—]+$");}
        static bool Same(string a,string b){
            return Valid(a)&&Valid(b)&&string.Equals(Regex.Replace(a,@"\s+",""),Regex.Replace(b,@"\s+",""),StringComparison.OrdinalIgnoreCase);
        }
        async Task<T> Get<T>(string mode,string sn,string key,bool byName=false){
            if(!Stations.IsRouteLookup(mode)||!Valid(key))throw new InvalidOperationException("缺少反查条件 "+mode);
            var input=json.Serialize(new{key=key,byName=byName});
            string k=mode+input;
            Task<string> job;
            lock(cache){
                if(!cache.TryGetValue(k,out job)){
                    job=lookup(mode,sn,input);
                    cache[k]=job;
                }
            }
            try{
                var v=json.Deserialize<T>(await job);
                if((object)v==null)throw new InvalidOperationException("页面未返回结果 "+mode);
                return v;
            }
            catch{
                lock(cache){
                    Task<string> current;
                    if(cache.TryGetValue(k,out current)&&current==job)cache.Remove(k);
                }
                throw;
            }
        }
        static RouteResolution Hint(string status,string message){
            return new RouteResolution{Status=status,Message=message};
        }
        static string NameOnly(string value){return Regex.Split(value??"",@"[（(]")[0].Trim();}
        static string Station(Step w){return Valid(w.station)?w.station:"工位未维护";}
        public async Task<RouteResolution> ResolveAsync(FlowCard card){
            var m=card.Context;
            if(m==null)throw new InvalidOperationException("缺少路线核对字段");
            string sn=card.Barcode;
            if(m.action=="repair"){
                string route=(m.repair??"").Split(new[]{" / "},StringSplitOptions.None)[0];
                return await Expand(sn,new[]{new Option{Parent=new Parent(),Order=new Order{route=route}}},"返修路线","返修任务路线");
            }
            if(m.action!="ascend"||card.Completed!=true){
                var station=m.station;
                var code="";
                if(!Valid(station)&&Valid(card.Next)&&!Regex.IsMatch(card.Next,"待确认|待核实|未确认|生产完成")){
                    string label=Stations.Clean(card.Next).Replace("（首道待执行）","");
                    string id;
                    bool known=Stations.ProcessCodes.TryGetValue(label,out id);
                    var w=await Get<Step>("workplace",sn,known?id:label,!known);
                    if(!Same(CleanName(w.name),CleanName(label)))throw new InvalidOperationException("工序名称与基本信息不符 "+w.name);
                    station=Station(w);code=w.code;
                }
                return new RouteResolution{Status=m.source,Options=new[]{new NextStep{Process=card.Next,ProcessCode=code,Workplace=station??""}}};
            }
            if(!Valid(card.Material)||!Valid(card.WorkOrder)||!Valid(m.route))return Hint("待核实","流程卡缺少物料、工单或工艺路线");
            var parents=await Get<Parent[]>("parents",sn,card.Material);
            if(parents.Length==0){
                if(m.kind=="成品"||m.kind=="最终成品"||m.kind=="产成品")return Hint("生产完成","成品已完成末道工序，MES 上级 BOM 为 0 条");
                return Hint("未匹配到上级BOM","MES 上级 BOM 为 0 条，物料类别 "+m.kind);
            }
            var options=new List<Option>();
            var notes=new List<string>();
            var uncertain=false;
            foreach(var p in parents.GroupBy(x=>x.material).Select(x=>x.First())){
                try{
                    var set=await Get<OrderSet>("orders",sn,p.material);
                    if(!set.orders.Any()){
                        var mat=await Get<Material>("defaultRoute",sn,p.material);
                        if(!Valid(mat.route))throw new InvalidOperationException("未维护默认工艺路线");
                        options.Add(new Option{Parent=p,Default=mat,Rank=Same(m.spec,mat.spec)?1:0});
                        notes.Add(p.material+(set.count==0?" 上阶工单未开立":" 暂无已下达且未结案的工单"));
                        continue;
                    }
                    foreach(var o in set.orders){
                        if(o.material!=p.material||o.parts==null||!o.parts.Contains(card.Material)){
                            notes.Add(o.id+" 工单 BOM 未匹配子件 "+card.Material);continue;
                        }
                        if(Valid(m.sale)&&Valid(o.sale)&&!Same(m.sale,o.sale)){
                            notes.Add(o.id+" 销售订单不一致");continue;
                        }
                        int rank=2+(Same(card.WorkOrder,o.origin)?8:0)+(Same(m.sale,o.sale)?4:0)+(Same(o.spec,m.spec)?1:0);
                        options.Add(new Option{Parent=p,Order=o,Rank=rank});
                    }
                }catch(OperationCanceledException){throw;}
                catch(Exception ex){uncertain=true;notes.Add(p.material+" "+p.name+" · "+ex.Message);}
            }
            if(options.Count==0)return Hint("上阶待核实",string.Join("；",notes));
            // A single parent material gives every order the same fallback spec.
            bool discriminate=options.Select(x=>x.Parent.material).Distinct().Count()>1||
                options.Any(x=>x.Order!=null&&Valid(x.Order.spec));
            int highest=options.Max(o=>o.Rank);
            if(discriminate&&options.Count>1&&Valid(m.spec)&&options.Count(o=>o.Rank==highest)>1){
                foreach(var o in options.Where(x=>x.Order!=null&&!Valid(x.Order.spec))){
                    try{
                        var mat=await Get<Material>("defaultRoute",sn,o.Parent.material);
                        if(Same(m.spec,mat.spec))o.Rank++;
                    }catch(OperationCanceledException){throw;}
                    catch(Exception ex){notes.Add("规格未确认 "+o.Parent.material+" "+ex.Message);}
                }
            }
            int best=options.Max(x=>x.Rank);
            var selected=options.Where(x=>x.Rank==best).ToList();
            if(selected.Count<options.Count)notes.Add("按有效工单、来源工单、销售订单及规格筛选，排除 "+(options.Count-selected.Count)+" 项");
            return await Expand(sn,selected,uncertain?"候选待核实":"预计下一工序",string.Join("；",notes));
        }
        async Task<RouteResolution> Expand(string sn,IEnumerable<Option> options,string status,string note){
            var items=new List<NextStep>();
            foreach(var o in options){
                var p=o.Parent;var order=o.Order;
                string key=order!=null?order.route:o.Default.route;
                string id=order!=null?order.id:"";
                try{
                    var route=await Get<Route>("route",sn,key);
                    if(!route.steps.Any()||order!=null&&Valid(order.routeName)&&!Same(route.name,order.routeName))
                        throw new InvalidOperationException("工单与路线详情不一致");
                    foreach(var s in route.steps){
                        var item=new NextStep{Material=p.material,MaterialName=p.name,Order=id,Route=route.code+" "+route.name,Process=s.name,ProcessCode=s.code,
                            Note=order==null?"物料默认路线":Valid(id)?"工单 BOM 已核对子件":"返修路线首道"};
                        try{
                            var w=await Get<Step>("workplace",sn,s.code);
                            if(!Same(s.name,w.name)||w.code!=s.code)throw new InvalidOperationException("工序名称或编码不一致");
                            item.Workplace=Station(w);
                        }catch(OperationCanceledException){throw;}
                        catch(Exception e){item.Note+=" · "+e.Message;item.Workplace="工位待核实";status="候选待核实";}
                        items.Add(item);
                    }
                }catch(OperationCanceledException){throw;}
                catch(Exception e){items.Add(new NextStep{Material=p.material,MaterialName=p.name,Order=id,Route=key,Note=e.Message});status="候选待核实";}
            }
            return new RouteResolution{Status=items.Count>1?"多个候选":status,Projected=true,Options=items.ToArray(),Message=note};
        }
        static string CleanName(string s){
            return NameOnly(s).Replace("-","").Replace("檢","检").Replace("驗","验").Replace("報","报").Replace("膠","胶").Replace("補","补").Replace("轉","转").Replace("預","预").Replace("粗坯","粗胚");
        }
    }
}
