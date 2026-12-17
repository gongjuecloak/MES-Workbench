using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Linq;
using System.Windows.Forms;
using Mes.Fast19;
internal partial class Desk {
    static Color C(string hex){return ColorTranslator.FromHtml("#"+hex);}
    static readonly Color ink=C("192E48"),slate=C("566D86"),gray=C("74869C"),paper=C("F1F5FA"),line=C("DAE3ED"),blue=C("205CE1"),teal=C("007B69"),white=Color.White;
    static readonly Font small=Face(9),regular=Face(10),strong=Face(10,true),heading=Face(14,true),mono=new Font("Consolas",10.5F);
    static Font Face(float n,bool bold=false){return new Font("Microsoft YaHei UI",n,bold?FontStyle.Bold:FontStyle.Regular);}
    static GraphicsPath Box(RectangleF b,float r){
        var p=new GraphicsPath();float d=r*2;
        p.AddArc(b.X,b.Y,d,d,180,90);p.AddArc(b.Right-d,b.Y,d,d,270,90);
        p.AddArc(b.Right-d,b.Bottom-d,d,d,0,90);p.AddArc(b.X,b.Bottom-d,d,d,90,90);
        p.CloseFigure();return p;
    }
    static void Rounded(Graphics g,Rectangle rect,int r,Color fill,Color outline){
        if(rect.Width<=2*r||rect.Height<=2*r)return;
        g.SmoothingMode=SmoothingMode.AntiAlias;
        using(var path=Box(new RectangleF(rect.X+.5F,rect.Y+.5F,rect.Width-1.2F,rect.Height-1.2F),r))
        using(var b=new SolidBrush(fill))using(var pen=new Pen(outline)){g.FillPath(b,path);g.DrawPath(pen,path);}
    }
    sealed class Surface:Panel{
        public Color Stroke=line,Outer=paper;
        public int Radius=12;
        public Surface(){DoubleBuffered=true;ResizeRedraw=true;BackColor=white;}
        protected override void OnPaint(PaintEventArgs e){
            e.Graphics.Clear(Outer);Rounded(e.Graphics,ClientRectangle,Radius,BackColor,Stroke);base.OnPaint(e);
        }
    }
    sealed class ActionKey:Button{
        public string Glyph="";
        public Color Fill=white,Stroke=line,Outside=white;
        bool over,pressed;
        public ActionKey(){FlatStyle=FlatStyle.Flat;FlatAppearance.BorderSize=0;DoubleBuffered=true;Cursor=Cursors.Hand;Font=strong;}
        protected override void OnMouseEnter(EventArgs e){over=true;Invalidate();base.OnMouseEnter(e);}
        protected override void OnMouseLeave(EventArgs e){over=pressed=false;Invalidate();base.OnMouseLeave(e);}
        protected override void OnMouseDown(MouseEventArgs e){pressed=true;Invalidate();base.OnMouseDown(e);}
        protected override void OnMouseUp(MouseEventArgs e){pressed=false;Invalidate();base.OnMouseUp(e);}
        protected override void OnPaint(PaintEventArgs e){
            var g=e.Graphics;g.Clear(Outside);
            var bg=Enabled?Fill:C("F1F4F8");
            var fg=Enabled?ForeColor:C("8191A4");
            if(Enabled&&(over||pressed))bg=Fill==white?C("E8F1FF"):ControlPaint.Dark(bg,pressed?.19F:.08F);
            Rounded(g,ClientRectangle,7,bg,Enabled?(Focused?blue:Stroke):C("E1E7EE"));
            var flags=TextFormatFlags.SingleLine|TextFormatFlags.VerticalCenter|TextFormatFlags.NoPadding|TextFormatFlags.EndEllipsis;
            int w=TextRenderer.MeasureText(g,Text,Font,new Size(2000,80),flags).Width;
            int offset=Glyph==""?0:26;
            int x=Math.Max(4,(Width-w-offset)/2),y=Height/2;
            using(var pen=new Pen(fg,1.8F)){
                pen.LineJoin=LineJoin.Round;pen.StartCap=pen.EndCap=LineCap.Round;
                if(Glyph=="find"){g.DrawEllipse(pen,x+1,y-8,12,12);g.DrawLine(pen,x+12,y+3,x+17,y+8);}
                if(Glyph=="scan"){
                    foreach(int i in new[]{-1,1})foreach(int j in new[]{-1,1}){
                        int a=x+9+i*8,b=y+7*j;g.DrawLine(pen,a,b,a-i*4,b);g.DrawLine(pen,a,b,a,b-j*4);
                    }
                    g.DrawLine(pen,x+3,y,x+15,y);
                }
                if(Glyph=="file"){
                    g.DrawLine(pen,x+8,y-7,x+8,y+3);g.DrawLines(pen,new[]{new Point(x+4,y-1),new Point(x+8,y+3),new Point(x+12,y-1)});
                    g.DrawLine(pen,x+2,y+7,x+14,y+7);
                }
                if(Glyph=="copy"){g.DrawRectangle(pen,x+5,y-4,9,11);g.DrawLines(pen,new[]{new Point(x+2,y+3),new Point(x+2,y-7),new Point(x+10,y-7)});}
            }
            TextRenderer.DrawText(g,Text,Font,new Rectangle(x+offset,0,Width-x-offset-2,Height),fg,flags);
        }
    }
    readonly Panel workspace=new Panel{Dock=DockStyle.Fill,BackColor=paper};
    readonly Surface bar=new Surface(),results=new Surface(),entryBox=new Surface{Outer=white,Radius=7},detailPanel=new Surface();
    readonly Panel header=new Panel{BackColor=white},statusDot=new Panel(),empty=new Panel{BackColor=white};
    readonly Label session=new Label(),countLabel=new Label(),pickHint=new Label(),inputTitle=new Label(),instructions=new Label(),channelTitle=new Label(),section=new Label(),detailTitle=new Label(),detailFields=new Label(),notice=new Label(),title=new Label(),version=new Label();
    readonly ActionKey probe=new ActionKey(),clear=new ActionKey(),copy=new ActionKey();
    readonly ToolTip tip=new ToolTip{ShowAlways=true,AutoPopDelay=11000};
    float density=1;
    int Px(int n){return (int)Math.Round(n*density);}
    void Position(Control control,int x,int y,int w,int h){control.SetBounds(Px(x),Px(y),Math.Max(1,Px(w)),Math.Max(1,Px(h)));}
    void LabelOn(Control parent,Label l,string caption,Font font,Color color){
        parent.Controls.Add(l);l.Text=caption;l.ForeColor=color;l.Font=font;l.AutoEllipsis=true;l.TextAlign=ContentAlignment.MiddleLeft;
    }
    void KeyOn(Control parent,ActionKey key,string caption,string glyph,Color bg,Color fg,EventHandler handler){
        key.Text=caption;key.Fill=bg;key.Stroke=bg==white?line:bg;key.ForeColor=fg;key.Glyph=glyph;
        key.Click+=handler;parent.Controls.Add(key);
    }
    // This form only owns the controls. It must never become a desktop window.
    protected override void SetVisibleCore(bool value){base.SetVisibleCore(false);}
    internal void InitializeHidden(){
        var handle=Handle;
        var browserHandle=web.Handle;
        Init(this,EventArgs.Empty);
    }
    public Desk(string origin){
        config=LoadDesktopSettings(origin);
        host=config.Origin;
        Text="MES 工作台 · 登录生产系统";
        AutoScaleMode=AutoScaleMode.None;
        Font=regular;
        using(var g=CreateGraphics())density=g.DpiX/96F;
        ClientSize=new Size(Px(1340),Px(820));MinimumSize=new Size(Px(990),Px(600));
        StartPosition=FormStartPosition.CenterScreen;
        BackColor=paper;
        web.Dock=DockStyle.Fill;Controls.Add(web);Controls.Add(workspace);workspace.BringToFront();
        workspace.Controls.AddRange(new Control[]{header,bar,results,detailPanel});
        header.Paint+=(s,e)=>{
            var g=e.Graphics;
            using(var p=new Pen(line))g.DrawLine(p,0,header.Height-1,header.Width,header.Height-1);
            Rounded(g,new Rectangle(Px(22),Px(12),Px(36),Px(36)),Px(9),blue,blue);
            using(var p=new Pen(white))foreach(int j in new[]{0,3,4,7,10,11,12,15,18}){
                p.Width=Math.Max(1,density);
                g.DrawLine(p,Px(31+j),Px(21),Px(31+j),Px(j%3==0?39:36));
            }
        };
        LabelOn(header,title,"莹信 MES   /   条码工序查询",heading,ink);
        LabelOn(header,version,"FAST 25",new Font("Segoe UI",9,FontStyle.Bold),blue);version.BackColor=C("EEF4FF");version.TextAlign=ContentAlignment.MiddleCenter;
        LabelOn(header,session,"连接中",regular,slate);
        header.Controls.Add(statusDot);
        statusDot.Paint+=(s,e)=>{e.Graphics.SmoothingMode=SmoothingMode.AntiAlias;using(var b=new SolidBrush(session.ForeColor))e.Graphics.FillEllipse(b,1,1,Px(8),Px(8));};
        LabelOn(header,channelTitle,"查询并发",small,slate);
        header.Controls.Add(parallel);parallel.Minimum=1;parallel.Maximum=12;parallel.Value=config.Parallelism;parallel.TextAlign=HorizontalAlignment.Center;
        LabelOn(bar,inputTitle,"产品条码",strong,ink);
        LabelOn(bar,instructions,"粘贴多条或扫码输入     Enter 查询   /   Shift + Enter 换行",small,gray);
        bar.Controls.Add(entryBox);
        entryBox.Controls.Add(input);
        input.Font=mono;input.Multiline=true;input.MaxLength=2000000;input.WordWrap=false;input.ScrollBars=ScrollBars.Vertical;
        input.BorderStyle=BorderStyle.None;input.ForeColor=ink;input.BackColor=white;
        input.GotFocus+=(o,e)=>{entryBox.Stroke=blue;entryBox.Invalidate();};
        input.LostFocus+=(o,e)=>{entryBox.Stroke=line;entryBox.Invalidate();};
        input.KeyDown+=(o,e)=>{if(e.KeyCode==Keys.Enter&&!e.Shift){e.SuppressKeyPress=true;if(!busy)go.PerformClick();}};
        input.TextChanged+=(o,e)=>{
            if(busy)return;
            if(currentBatch){InvalidateSnapshot();summary.Text="输入已更改，当前显示上次结果";info.Text="请重新查询后再实测";}
            UpdateButtons();
        };
        go=new ActionKey();save=new ActionKey();excel=new ActionKey();cancel=new ActionKey();
        KeyOn(bar,(ActionKey)go,"查询","find",blue,white,async(o,e)=>await RunQuery());
        KeyOn(bar,probe,"实测","scan",teal,white,async(o,e)=>await RunProbe());
        KeyOn(bar,(ActionKey)cancel,"停止","",white,C("B44740"),(o,e)=>{stop=true;UpdateButtons();info.Text="正在等待当前页面返回，随后停止";});
        KeyOn(bar,clear,"清空","",white,slate,(o,e)=>{input.Clear();input.Focus();});
        clear.Font=small;clear.Stroke=white;
        LabelOn(bar,pickHint,"",small,slate);
        tip.SetToolTip(go,"只查询 MES 流程卡和后续工序，不触发实测");
        tip.SetToolTip(probe,"只测勾选条码。未完成测当前工序，已完成测下道工序。扫码可能生成责任或接收记录，不点击提交。");
        tip.SetToolTip(clear,"清空输入框，保留当前结果供查看或导出");
        LabelOn(results,section,"工序明细",Face(11,true),ink);
        LabelOn(results,countLabel,"共 0 条",small,blue);
        countLabel.BackColor=C("EFF5FF");countLabel.TextAlign=ContentAlignment.MiddleCenter;
        LabelOn(results,summary,"",small,slate);
        KeyOn(results,(ActionKey)save,"CSV","file",white,slate,(o,e)=>Save());
        KeyOn(results,(ActionKey)excel,"Excel","file",white,teal,(o,e)=>SaveExcel());
        results.Controls.Add(grid);BuildTable();
        results.Controls.Add(empty);empty.Paint+=PaintEmpty;empty.Resize+=(s,e)=>empty.Invalidate();
        empty.Click+=(s,e)=>input.Focus();empty.BringToFront();
        LabelOn(detailPanel,detailTitle,"条码详情",strong,ink);
        LabelOn(detailPanel,detailFields,"",small,slate);
        KeyOn(detailPanel,copy,"复制详情","copy",white,slate,(o,e)=>{
            try{if(detail.TextLength>0){Clipboard.SetText(detailTitle.Text+"  "+detailFields.Text+Environment.NewLine+detail.Text);info.Text="已复制到剪贴板";}}
            catch(Exception ex){info.Text=ex.Message;}
        });
        copy.Font=small;
        detailPanel.Controls.Add(detail);detail.ReadOnly=true;detail.Multiline=true;detail.BorderStyle=BorderStyle.None;detail.BackColor=white;detail.ForeColor=slate;detail.Font=small;detail.ScrollBars=ScrollBars.Vertical;
        detailPanel.Paint+=(s,e)=>{using(var pen=new Pen(line))e.Graphics.DrawLine(pen,Px(17),Px(43),detailPanel.Width-Px(17),Px(43));};
        LabelOn(workspace,info,"正在连接 MES…",small,slate);
        info.TextChanged+=(s,e)=>tip.SetToolTip(info,info.Text);
        LabelOn(workspace,notice,config.EnableProbe?"实测仅扫码，不提交。MES 可能生成接收或责任记录。":"只读模式",small,gray);
        notice.TextAlign=ContentAlignment.MiddleRight;
        meter=new ProgressBar{Style=ProgressBarStyle.Continuous};workspace.Controls.Add(meter);
        workspace.SizeChanged+=(s,e)=>Arrange();
        FormClosed+=(s,e)=>tip.Dispose();
        Arrange();Details();UpdateButtons();
        Opacity=0;ShowInTaskbar=false;

        FormClosing+=(sender,args)=>{if(activeWork){args.Cancel=true;aborted=true;stop=true;}};
    }
    void Arrange(){
        int w=(int)(workspace.ClientSize.Width/density),h=(int)(workspace.ClientSize.Height/density);
        if(w<700||h<420)return;
        int margin=w<1100?14:22,inner=w-2*margin;
        int formH=h<670?106:122,bottom=h<690?112:h<800?132:154;
        int y=74+formH+14,b=h-42-bottom;
        Position(header,0,0,w,60);Position(title,70,2,274,56);Position(version,344,18,65,24);
        Position(channelTitle,w-352,2,64,56);Position(parallel,w-282,17,60,28);
        Position(statusDot,w-190,25,12,12);Position(session,w-171,2,168,56);
        Position(bar,margin,74,inner,formH);
        int split=inner-380;
        Position(inputTitle,18,7,74,32);Position(instructions,99,7,split-153,32);Position(clear,split-50,9,50,26);
        Position(entryBox,18,41,split-18,formH-56);Position(input,10,7,split-38,formH-70);
        Position(pickHint,split+22,7,336,32);
        int by=41+(formH-56-42)/2;
        Position(go,split+22,by,110,42);Position(probe,split+142,by,132,42);Position(cancel,split+284,by,77,42);
        Position(results,margin,y,inner,b-y-12);
        Position(section,18,2,76,50);Position(countLabel,98,15,82,24);
        Position(summary,196,2,inner-414,50);Position(save,inner-210,11,86,32);Position(excel,inner-114,11,96,32);
        Position(grid,2,54,inner-4,b-y-73);
        grid.Columns[3].DefaultCellStyle.Font=w<1100?small:regular;
        grid.Columns[TargetColumn].DefaultCellStyle.Font=w<1100?small:strong;
        grid.RowHeadersWidth=Px(w<1100?42:72);
        Position(empty,4,90,inner-8,b-y-112);
        Position(detailPanel,margin,b,inner,bottom);
        Position(detailTitle,18,2,285,40);Position(detailFields,304,2,inner-450,40);Position(copy,inner-128,7,110,30);
        Position(detail,18,52,inner-35,bottom-62);
        Position(meter,margin,h-38,inner,3);Position(info,margin,h-33,inner-353,29);Position(notice,w-margin-353,h-33,353,29);
        header.Invalidate();
    }
    void PaintEmpty(object sender,PaintEventArgs e){
        var g=e.Graphics;int x=empty.Width/2,y=empty.Height/2;
        var fmt=TextFormatFlags.HorizontalCenter|TextFormatFlags.VerticalCenter|TextFormatFlags.NoPadding;
        if(empty.Height>Px(126)){
            Rounded(g,new Rectangle(x-Px(27),y-Px(59),Px(54),Px(54)),12,C("EDF4FF"),C("EDF4FF"));
            using(var p=new Pen(blue,1.6F))foreach(int j in new[]{-12,-8,-7,-3,1,4,5,9,12})g.DrawLine(p,x+Px(j),y-Px(43),x+Px(j),y-Px(21));
        }else y-=Px(24);
        TextRenderer.DrawText(g,"等待查询条码",strong,new Rectangle(0,y+Px(4),empty.Width,Px(24)),ink,fmt);
        TextRenderer.DrawText(g,"在上方输入条码，按 Enter 读取 MES 工序记录",regular,new Rectangle(0,y+Px(30),empty.Width,Px(24)),gray,fmt);
    }
}
