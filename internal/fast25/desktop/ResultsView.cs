using System;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Linq;
using System.Windows.Forms;
internal partial class Desk {
    DataGridViewRow NewResultRow(string sn){
        var row=(DataGridViewRow)grid.RowTemplate.Clone();
        row.CreateCells(grid,sn,"待查询","未确认","未确认","待查询","");
        return row;
    }
    int hovered=-1;
    void HoverRow(int index){
        if(index==hovered)return;
        int old=hovered;hovered=index;
        if(old>=0&&old<grid.Rows.Count)grid.InvalidateRow(old);
        if(index>=0&&index<grid.Rows.Count)grid.InvalidateRow(index);
    }
    void BuildTable(){
        grid.BorderStyle=BorderStyle.None;
        grid.BackgroundColor=white;
        grid.AllowUserToAddRows=grid.AllowUserToDeleteRows=grid.AllowUserToResizeRows=false;
        grid.ReadOnly=true;grid.MultiSelect=false;grid.SelectionMode=DataGridViewSelectionMode.FullRowSelect;
        grid.RowHeadersVisible=true;grid.RowHeadersWidth=Px(46);grid.RowHeadersWidthSizeMode=DataGridViewRowHeadersWidthSizeMode.DisableResizing;
        grid.EnableHeadersVisualStyles=false;grid.ColumnHeadersHeightSizeMode=DataGridViewColumnHeadersHeightSizeMode.DisableResizing;
        grid.ColumnHeadersHeight=Px(36);grid.RowTemplate.Height=Px(36);
        grid.RowHeadersBorderStyle=grid.ColumnHeadersBorderStyle=DataGridViewHeaderBorderStyle.None;
        grid.CellBorderStyle=DataGridViewCellBorderStyle.None;
        grid.GridColor=C("E9EFF5");
        grid.ColumnHeadersDefaultCellStyle.BackColor=C("F3F6FA");grid.ColumnHeadersDefaultCellStyle.ForeColor=slate;
        grid.ColumnHeadersDefaultCellStyle.SelectionBackColor=C("F3F6FA");grid.ColumnHeadersDefaultCellStyle.SelectionForeColor=slate;
        grid.ColumnHeadersDefaultCellStyle.Font=Face(9,true);grid.ColumnHeadersDefaultCellStyle.Padding=new Padding(Px(8),0,0,0);
        grid.DefaultCellStyle.WrapMode=DataGridViewTriState.False;grid.DefaultCellStyle.Padding=new Padding(Px(8),0,Px(5),0);
        grid.DefaultCellStyle.SelectionBackColor=C("E9F2FF");grid.DefaultCellStyle.SelectionForeColor=ink;grid.DefaultCellStyle.ForeColor=ink;
        grid.DefaultCellStyle.Font=regular;
        string[] names={"产品条码","当前工序","已完成","下道工序","实测状态","工单 / 反馈"};
        int[] widths={227,122,79,163,126,222,1,124,1,1,1,1,1,151};
        int[] mins={184,78,58,121,95,90,1,100,1,1,1,1,1,114};
        for(int i=0;i<widths.Length;i++){
            grid.Columns.Add(new DataGridViewTextBoxColumn{HeaderText=i<6?names[i]:extraHeaders[i-6],
                Visible=widths[i]!=1,MinimumWidth=Px(Math.Max(5,mins[i])),FillWeight=widths[i],
                AutoSizeMode=widths[i]==1?DataGridViewAutoSizeColumnMode.None:DataGridViewAutoSizeColumnMode.Fill,
                SortMode=DataGridViewColumnSortMode.NotSortable});
        }
        grid.Columns[7].DisplayIndex=4;
        grid.Columns[7].HeaderText="下道来源";
        grid.Columns[TargetColumn].DisplayIndex=5;
        grid.Columns[TargetColumn].DefaultCellStyle.Font=strong;
        grid.Columns[0].DefaultCellStyle.Font=mono;
        grid.Columns[3].DefaultCellStyle.Font=regular;
        grid.Columns[5].DefaultCellStyle.ForeColor=slate;grid.Columns[5].DefaultCellStyle.Font=small;
        grid.Columns[7].DefaultCellStyle.ForeColor=slate;grid.Columns[7].DefaultCellStyle.Font=small;
        grid.Columns[2].HeaderCell.Style.Alignment=DataGridViewContentAlignment.MiddleCenter;
        grid.Columns[2].HeaderCell.Style.Padding=new Padding(0);
        grid.CellPainting+=DrawState;
        grid.CellFormatting+=(o,e)=>{
            if(e.RowIndex<0)return;
            if(e.ColumnIndex==5){var v=Brief(Convert.ToString(e.Value));e.Value=v.Length==0?"—":v;e.FormattingApplied=true;}
            if(e.ColumnIndex==7&&Convert.ToString(e.Value)=="预计下一工序"){
                e.CellStyle.ForeColor=C("6A50B8");e.CellStyle.SelectionForeColor=C("6A50B8");
            }
        };
        grid.CellMouseClick+=(s,e)=>{if(e.ColumnIndex==-1&&e.Button==MouseButtons.Left)ChangeCheck(e.RowIndex);};
        grid.CellMouseEnter+=(s,e)=>{
            HoverRow(e.RowIndex);
            grid.Cursor=e.ColumnIndex==-1&&currentBatch&&!busy&&(e.RowIndex<0||availableCodes.Contains(Value(grid.Rows[e.RowIndex],0)))?Cursors.Hand:Cursors.Default;
        };
        grid.MouseLeave+=(s,e)=>HoverRow(-1);
        grid.KeyDown+=(s,e)=>{if(e.KeyCode==Keys.Space&&grid.CurrentRow!=null){e.Handled=true;ChangeCheck(grid.CurrentRow.Index);}};
        grid.SelectionChanged+=(s,e)=>Details();
        grid.CellValueChanged+=(s,e)=>{if(e.RowIndex>=0&&grid.CurrentRow!=null&&grid.CurrentRow.Index==e.RowIndex&&(e.ColumnIndex==5||e.ColumnIndex==4))Details();};
    }
    void DrawState(object sender,DataGridViewCellPaintingEventArgs e){
        var g=e.Graphics;
        int col=e.ColumnIndex,i=e.RowIndex;
        bool header=i<0,selected=!header&&(e.State&DataGridViewElementStates.Selected)!=0;
        var rect=e.CellBounds;
        int cy=rect.Top+rect.Height/2;
        var bg=header?C("EFF4FA"):selected?C("E4EFFF"):hovered==i?C("EEF6FF"):i%2==0?white:C("F8FAFD");
        using(var b=new SolidBrush(bg))g.FillRectangle(b,rect);
        using(var p=new Pen(header?C("D9E3EF"):C("E7EDF5")))g.DrawLine(p,rect.Left,rect.Bottom-1,rect.Right,rect.Bottom-1);
        var flags=TextFormatFlags.NoPadding|TextFormatFlags.SingleLine|TextFormatFlags.VerticalCenter|TextFormatFlags.EndEllipsis|TextFormatFlags.NoPrefix;
        g.SmoothingMode=SmoothingMode.AntiAlias;
        if(col==-1){
            bool wide=rect.Width>Px(54);
            int cx=wide?rect.Left+Px(19):rect.Left+rect.Width/2;
            bool can=currentBatch&&(header?availableCodes.Count>0:availableCodes.Contains(Value(grid.Rows[i],0)));
            bool on=can&&(header?chosen.Count>0:chosen.Contains(Value(grid.Rows[i],0)));
            if(can||header){
                var box=new Rectangle(cx-Px(7),cy-Px(7),Px(14),Px(14));
                Color edge=busy?gray:blue;
                Rounded(g,box,Px(3),on?edge:white,on?edge:C("B7C8DE"));
                if(on)using(var p=new Pen(white,Math.Max(1.6f,density*1.5f))){
                    if(header&&chosen.Count<availableCodes.Count)g.DrawLine(p,cx-Px(4),cy,cx+Px(4),cy);
                    else g.DrawLines(p,new[]{new Point(cx-Px(4),cy),new Point(cx-Px(1),cy+Px(3)),new Point(cx+Px(4),cy-Px(3))});
                }
            }
            if(wide||!header&&!can){
                var seq=rect;
                if(wide){seq.X+=Px(29);seq.Width-=Px(29);}
                TextRenderer.DrawText(g,header?"#":(i+1).ToString(),small,seq,gray,flags|TextFormatFlags.HorizontalCenter);
            }
            if(selected)using(var b=new SolidBrush(blue))g.FillRectangle(b,rect.Left,rect.Y,Px(3),rect.Height);
            e.Handled=true;return;
        }
        string v=Convert.ToString(e.FormattedValue)??"";
        var font=header?grid.ColumnHeadersDefaultCellStyle.Font:e.CellStyle.Font;
        Color fg=header?C("475D78"):col==5||col==7?slate:ink;
        var area=rect;
        if(col==2){
            flags|=TextFormatFlags.HorizontalCenter;
            if(!header)fg=v=="是"?teal:v=="否"?C("AA5517"):gray;
        }else{area.X+=Px(10);area.Width-=Px(15);}
        if(!header&&col==TargetColumn){
            v=v.Replace("（可选）","");
            if(v.Length==0){v="—";fg=gray;}
            else fg=Value(grid.Rows[i],2)=="否"?C("A45B00"):ink;
        }
        if(!header&&col==7&&v=="预计下一工序"){
            fg=C("6B4BB5");
            int x=area.Left+Px(4),d=Px(4);
            using(var b=new SolidBrush(C("9270DC")))g.FillPolygon(b,new[]{new Point(x-d,cy),new Point(x,cy-d),new Point(x+d,cy),new Point(x,cy+d)});
            area.X+=Px(14);area.Width-=Px(14);
        }
        if(!header&&col==4){
            font=small;fg=slate;
            if(v.StartsWith("✓")){fg=teal;v="扫码通过";}
            else if(v.StartsWith("✗")||v.Contains("失败")){fg=C("C03839");if(v.StartsWith("✗"))v="不可";}
            else if(v==ReadyToTest)fg=blue;
            else if(v.Contains("受阻")||v.Contains("未确认")||v.Contains("待核实")||v==direction||v==waiting||v=="无模具关系"){
                fg=C("A45B00");if(v==waiting)v="待重测";
            }
            int d=Px(7);
            using(var b=new SolidBrush(fg))g.FillEllipse(b,area.Left,cy-d/2,d,d);
            area.X+=Px(14);area.Width-=Px(14);
        }
        if(!header&&col==5&&v=="—")fg=C("A7B8C9");
        if(area.Width>0)TextRenderer.DrawText(g,v,font,area,fg,flags);
        e.Handled=true;
    }

    void Details(){
        var r=grid.CurrentRow;
        empty.Visible=grid.Rows.Count==0;
        copy.Enabled=r!=null;
        if(r==null){
            detailTitle.Text="条码详情";detailFields.Text="";
            detail.Text="选中任意一行，查看完整报错、工位、上阶工单及路线依据。";return;
        }
        detailTitle.Text="详情    "+Value(r,0);
        detailFields.Text=string.Join("     ",new int[]{6,12,8,10}.Where(i=>Value(r,i).Length>0).Select(i=>extraHeaders[i-6]+"  "+Value(r,i)));
        tip.SetToolTip(detailFields,detailFields.Text);
        string note=Value(r,5);
        detail.Text=string.Join("\r\n",new[]{TargetDescription(r)+"     ·     "+Value(r,4)+"     "+note,
            Convert.ToString(r.Tag).Trim().Replace("\r\n","\n").Replace("\n","\r\n")}.Where(t=>t.Length>0));
        detail.SelectionStart=0;detail.ScrollToCaret();
    }
}
