using System;
using System.Linq;
using System.Threading.Tasks;
using System.Web.Script.Serialization;
using Mes.Fast19;
internal class ReverseCases{
 static void Require(bool value){if(!value)throw new Exception("Bad route resolution");}
 static void Main(){Test().GetAwaiter().GetResult();}
 static async Task Test(){
 var json=new JavaScriptSerializer();
 int called=0;
 string which="";
 var m=new RouteContext{action="ascend",kind="半成品",route="R-1",spec="A",sale="SO-1"};
 Func<FlowCard> card=()=>new FlowCard("https://mes.example.org","SN00001",new[]{"裁切报工","是","后续工序待确认","e","MAT010","—","WORK01","","SN00001",json.Serialize(m)});
 Func<RouteResolver> resolver=()=>new RouteResolver((mode,sn,payload)=>{
  called++;object v=null;
  var a=new RouteResolver.Order{id="W-1",route="R-2",material="P-1",parts=new[]{"MAT010"}};
  var b=new RouteResolver.Order{id="W-2",route="R-2",material="P-1",parts=new[]{"MAT010"}};
  if(which=="link")b.origin="WORK01";
  if(which=="sale")a.sale="SO-1";
  if(which=="spec"){a.spec="A";b.spec="B";}
  if(which=="bad"){a.parts=new[]{"MAT010B"};b.parts=new[]{"MAT010B"};}
  if(which=="middle")a.inputs=new[]{new RouteResolver.Input{material="MAT010",code="OP-2"}};
  if(which=="unique"||which=="middle")b.parts=new[]{"OTHER"};
  switch(mode){
    case "parents":v=which=="empty"?new RouteResolver.Parent[0]:new[]{new RouteResolver.Parent{material="P-1",name="预型"}};break;
    case "orders":v=new {count=which=="noOrder"?0:2,orders=which=="noOrder"?new RouteResolver.Order[0]:new[]{a,b}};break;
    case "defaultRoute":v=new {route="R-2",spec="A"};break;
    case "route":v=new {code="R-2",name="预型",all=new[]{new {code="OP-2",name="接收"}},steps=new[]{new {code="OP-1",name="預型自檢"}}};break;
    case "workplace":v=new {code=which=="middle"?"OP-2":"OP-1",name=which=="middle"?"接收":"預型自檢",station="A1"};break;
    default:throw new Exception(mode);
  }
  return Task.FromResult(json.Serialize(v));
 });
 var cache=resolver();
 var first=await cache.ResolveAsync(card());
 Require(first.Status=="多个候选"&&first.Options.Length==2);
 int count=called;await cache.ResolveAsync(card());Require(called==count);
 foreach(var key in new[]{"link","sale","spec"}){
  which=key;var z=await resolver().ResolveAsync(card());
  Require(z.Status=="多个候选"&&z.Options.Length==2);
 }
 which="unique";var unique=await resolver().ResolveAsync(card());
 Require(unique.Status=="预计下一工序"&&unique.Options.Single().Order=="W-1");
 which="middle";var mid=await resolver().ResolveAsync(card());Require(mid.Status=="预计下一工序"&&mid.Options.Single().ProcessCode=="OP-2");
 which="bad";Require((await resolver().ResolveAsync(card())).Options.Length==0);
 which="noOrder";var d=await resolver().ResolveAsync(card());
 Require(d.Options.Length==0&&d.Message.Contains("上阶工单未开立"));
 which="empty";Require((await resolver().ResolveAsync(card())).Status=="上阶待核实");
 m.kind="成品";Require((await resolver().ResolveAsync(card())).Status=="生产完成");
 int calls=0;
 var gate=new TaskCompletionSource<string>();
 var shared=new RouteResolver((mode,sn,payload)=>{calls++;return gate.Task;});
 var pending=Enumerable.Range(0,250).Select(i=>shared.ResolveAsync(card())).ToArray();
 Require(calls==1);gate.SetResult("[]");
 Require((await Task.WhenAll(pending)).All(x=>x.Status=="生产完成")&&calls==1);
 var bad=new TaskCompletionSource<string>();
 int retries=0;
 var recover=new RouteResolver((mode,sn,payload)=>++retries==1?bad.Task:Task.FromResult("[]"));
 var one=recover.ResolveAsync(card());var two=recover.ResolveAsync(card());
 bad.SetException(new InvalidOperationException("timeout"));
 try{await Task.WhenAll(one,two);}catch(InvalidOperationException){}
 Require(one.IsFaulted&&two.IsFaulted&&retries==1);
 Require((await recover.ResolveAsync(card())).Status=="生产完成"&&retries==2);
 Console.WriteLine("PASS: 250 concurrent matches, failed lookup recovery");
 Console.WriteLine("PASS: ambiguous orders, matching, BOM mismatch, no order, no parent, reuse");
 }
}
