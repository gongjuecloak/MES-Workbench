using System;
using System.Drawing;
using System.Linq;
using System.Windows.Forms;
using Mes.Fast19;

internal partial class Desk {
    void SelfTest(){
        ready=signedIn=true;
        UpdateButtons();
        input.Text="X";go.PerformClick();
        if(busy||grid.Rows.Count!=1||Value(grid.Rows[0],1)!="格式错误"||probeActive||probe.Enabled||!info.Text.Contains("未执行实测"))throw new Exception("query only");
        if(grid.Rows[0].Height!=Px(36))throw new Exception("batch row height");
        grid.Rows.Clear();
        string[] list=Enumerable.Range(1,11).Select(i=>"SN-FK2307-2600"+i.ToString("000")).ToArray();
        input.Text=string.Join("\r\n",list);input.SelectionStart=0;
        string[] samples={"待实测","待实测","未扫码","扫码通过","不可","未扫码","需选择升阶方向","未扫码","待实测","待实测","未扫码"};
        grid.Rows.AddRange(list.Select(NewResultRow).ToArray());
        for(int i=0;i<list.Length;i++){
            string sn=list[i],status=samples[i];
            bool predicted=i==2||i==7;
            string source=predicted?"预计下一工序":i==10?"多个候选":"当前路线";
            string done=i==5||i==8?"否":"是";
            string current=predicted||i==10?"裁切报工":i==4?"成型移转":i==5?"入模成型":i%2==0?"粗胚检验":"成型整理";
            string next=predicted||i==10?"預型自檢":i==4?"胶合接收":i==5?"成型水检":i%2==0?"XRAY检验（可选）":"粗胚检验";
            string message=predicted?"已核对上阶工单及 BOM 子件":i==4?"工序任务 SN 已满【82361】":i==5?"当前工序未完成":i==6?"存在多个升阶方向【85087】":i==10?"匹配到多张上阶工单":i==3?"仅扫码，未提交":"";
            if(i==8){current="成型水检";next="成型整理（可选）";}
            var rec=new[]{current,done,next,"路线匹配 "+next,"TEST001","—","WO-DEMO-001","",sn,"{\"source\":\"当前路线\"}"};
            snapshot[sn]=rec;
            grid.Rows[i].SetValues(sn,current,done,next,i==3?"✓ 扫码通过":i==4?"✗ 不可":status,message,predicted?"預型":"成型",source,"","","","","");
            if(predicted||i==10){
                rec[2]="反查中";rec[9]="{\"action\":\"ascend\"}";
                var step=new NextStep{Process="預型自檢",ProcessCode="PROC-196",Material="TEST002",MaterialName="預型前叉",Order="WO-DEMO-002",Route="PROC-226 车架预型",Workplace="预型"};
                var match=new RouteResolution{Projected=true,Status=source,Options=i==10?new[]{step,step}:new[]{step},Message=message};
                var card=new FlowCard(host,sn,rec);
                ApplyStep(grid.Rows[i],match);
                step.ProcessCode="PROC-999";
                MarkProjected(grid.Rows[i],card,match);
                if(projected.ContainsKey(sn))throw new Exception("target mismatch");
                step.ProcessCode="PROC-196";
                MarkProjected(grid.Rows[i],card,match);
            }
            else if(done=="否"||status==ReadyToTest)MarkReady(grid.Rows[i],new FlowCard(host,sn,rec));
            else grid.Rows[i].Cells[TargetColumn].Value=next;
            grid.Rows[i].Tag="流程卡   ·   当前工单 WO-DEMO-001   ·   物料 TEST001   ·   "+current+"\n"+(predicted?"上阶工单 WO-DEMO-002    ·    TEST002   預型前叉    ·    PROC-226  车架预型    ·    PROC-196  預型自檢":"工艺路线已匹配   ·   "+next);
        }
        currentBatch=true;EndBatch();grid.CurrentCell=grid.Rows[5].Cells[0];Details();
        info.Text="界面预览    ·    演示数据";
        if(Environment.GetEnvironmentVariable("MES_DESK_PREVIEW")=="1"){
            foreach(var size in new[]{new Size(Px(1400),Px(840)),new Size(Px(1000),Px(626))}){
                ClientSize=size;Arrange();Update();
                using(var image=new Bitmap(workspace.Width,workspace.Height)){
                    workspace.DrawToBitmap(image,new Rectangle(Point.Empty,image.Size));
                    image.Save("obj/preview"+Math.Round(size.Width/density)+".png",System.Drawing.Imaging.ImageFormat.Png);
                }
            }
        }
        if(SelectionForProbe().Count!=7||!probe.Enabled||!go.Enabled||!Untouched("排队待处理")||Untouched("✓ 扫码通过")||ResultLabel(new[]{"否","【85087】"})!=direction)throw new Exception("eligibility");
        if(Eligible(grid.Rows[10])||!Eligible(grid.Rows[5])||TargetName(grid.Rows[5])!="入模成型"||TargetName(grid.Rows[8])!="成型水检"||TargetName(grid.Rows[1])!="粗胚检验")throw new Exception("current vs next");
        var prev=grid.Rows[5];
        prev.Cells[TargetColumn].Value=Value(prev,3);
        if(Eligible(prev))throw new Exception("wrong station");
        prev.Cells[TargetColumn].Value=Value(prev,1);
        var sample=(string[])snapshot[list[5]].Clone();
        sample[1]="未确认";MarkReady(prev,new FlowCard(host,list[5],sample));
        if(Eligible(prev))throw new Exception("unknown status");
        MarkReady(prev,new FlowCard(host,list[5],snapshot[list[5]]));
        var nextData=ProbeData(SelectionForProbe())[list[2]];
        if(nextData[2]!="预型自检"||nextData[4]!="TEST002"||nextData[6]!="WO-DEMO-002"||snapshot[list[2]][2]!="反查中")throw new Exception("projected context");
        ChangeCheck(0);if(SelectionForProbe().Count!=6)throw new Exception("row toggle");
        ChangeCheck(2);if(SelectionForProbe().Count!=5)throw new Exception("projected");
        ChangeCheck(-1);if(SelectionForProbe().Count!=7)throw new Exception("all");
        ChangeCheck(-1);if(probe.Enabled||SelectionForProbe().Count!=0)throw new Exception("none");
        ChangeCheck(2);if(SelectionForProbe().Count!=1)throw new Exception("single");
        // Cancel at enqueue. No WebView or production station is initialized in the UI test.
        int queued=0;
        grid.CellValueChanged+=(o,e)=>{
            if(e.ColumnIndex!=4||e.RowIndex<0||Value(grid.Rows[e.RowIndex],4)!="排队待处理")return;
            queued++;
            cancel.PerformClick();
        };
        probe.PerformClick();
        if(busy||!stop||queued!=1||Value(grid.Rows[2],4)!=waiting||Value(grid.Rows[0],4)!=ReadyToTest||SelectionForProbe().Count!=1||activeCodes.Count!=0)throw new Exception("probe selection");
        input.AppendText("X");if(probe.Enabled||currentBatch||SelectionForProbe().Count!=0)throw new Exception("dirty input");
    }
}
