using System;
using System.Collections.Generic;
using System.Linq;
using System.Threading.Tasks;
using System.Windows.Forms;
using Mes.Fast19;
using Microsoft.Web.WebView2.WinForms;
internal partial class Desk : Form {
    static readonly string[] extraHeaders={"下道工位","工序来源","上阶物料编码","上阶物料名称","上阶工单","对应工艺路线","下道工序编码","实测工序"};
    static readonly int[] extraWidths={150,135,165,245,195,245,110,155};
    static string JoinSteps(NextStep[] options,Func<NextStep,string> field){
        return string.Join(" / ",options.Select(field).Where(t=>!string.IsNullOrWhiteSpace(t)).Distinct());
    }
    static void ApplyStep(DataGridViewRow row,RouteResolution result){
        var c=row.Cells;var a=result.Options;
        c[6].Value=JoinSteps(a,t=>t.Workplace);
        c[7].Value=result.Status;
        c[8].Value=JoinSteps(a,t=>t.Material);
        c[9].Value=JoinSteps(a,t=>t.MaterialName);
        c[10].Value=JoinSteps(a,t=>t.Order);
        c[11].Value=JoinSteps(a,t=>t.Route);
        c[12].Value=JoinSteps(a,t=>t.ProcessCode);
        if(a.Length==0||result.Projected){
            string label=JoinSteps(a,t=>(t.Process??"").Split('(','（')[0].Trim());
            c[3].Value=result.Status=="多个候选"||result.Status.Contains("待核实")?"待核实":label.Length>0?label:result.Status;
            c[4].Value=result.Status=="生产完成"?"无需实测":"未扫码";
            c[5].Value=string.Join(" · ",new[]{result.Status,result.Message,JoinSteps(a,t=>t.Note)}.Where(t=>!string.IsNullOrWhiteSpace(t)));
        }
        row.Tag+="\n"+result.Status+" "+result.Message+"\n"+string.Join("\n",a.Select(t=>t.Describe()));
    }
}
