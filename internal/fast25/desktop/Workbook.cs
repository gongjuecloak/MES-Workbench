using System;
using System.Collections.Generic;
using System.IO;
using System.IO.Compression;
using System.Linq;
using System.Text;
using System.Threading.Tasks;
using System.Windows.Forms;
using System.Xml;

internal partial class Desk {
    static readonly Dictionary<string,string> reasons = new Dictionary<string,string>{
        {"85087","存在多个升阶方向，请选择下一阶任务"},
        {"82361","工序任务 SN 已满"},
        {"42958","所扫模具与工序任务要求不一致"},
        {"41202","未匹配到可开工任务"},
        {"41885","前置工序尚未完成移转"}
    };
    static string Brief(string full){
        foreach(var item in reasons){
            var key="【"+item.Key+"】";
            if(full.Contains(key))return key+" "+item.Value;
        }
        if(full.Contains("【41616】")&&full.Contains("入模成型")&&full.Contains("开工并报工"))
            return "【41616】请先在入模成型开工并报工";
        return full.Replace('\n',' ').Replace('\r',' ').Trim();
    }
    async void SaveExcel(){
        if(grid.Rows.Count==0){info.Text="暂无可导出记录";return;}
        exporting=true;UpdateButtons();
        try{
            string file=Path.Combine(AppDomain.CurrentDomain.BaseDirectory,"下道工序_"+DateTime.Now.ToString("yyyyMMdd_HHmmss_fff")+".xlsx");
            var snapshot=grid.Rows.Cast<DataGridViewRow>().Select(row=>row.Cells.Cast<DataGridViewCell>()
                .Select(c=>Convert.ToString(c.Value)).Concat(new[]{Convert.ToString(row.Tag).Trim()}).ToArray()).ToArray();
            await Task.Run(()=>WriteWorkbook(file,snapshot));
            info.Text="已导出 "+snapshot.Length+" 条到 "+file;
        }catch(Exception ex){info.Text="导出失败  "+ex.Message;}
        finally{exporting=false;UpdateButtons();}
    }
    const string sheetNs="http://schemas.openxmlformats.org/spreadsheetml/2006/main";
    const string relNs="http://schemas.openxmlformats.org/officeDocument/2006/relationships";
    static void WritePart(ZipArchive archive,string path,string xml){
        using(var w=new StreamWriter(archive.CreateEntry(path).Open(),new UTF8Encoding(false)))w.Write(xml);
    }
    internal static void WriteWorkbook(string path,string[][] snapshot){
        using(var file=new FileStream(path,FileMode.CreateNew,FileAccess.Write,FileShare.None))
        using(var archive=new ZipArchive(file,ZipArchiveMode.Create)){
            WritePart(archive,"[Content_Types].xml",
                "<Types xmlns='http://schemas.openxmlformats.org/package/2006/content-types'>"+
                "<Default Extension='rels' ContentType='application/vnd.openxmlformats-package.relationships+xml'/>"+
                "<Default Extension='xml' ContentType='application/xml'/>"+
                "<Override PartName='/xl/workbook.xml' ContentType='application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml'/>"+
                "<Override PartName='/xl/styles.xml' ContentType='application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml'/>"+
                "<Override PartName='/xl/worksheets/sheet1.xml' ContentType='application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml'/>"+
                "<Override PartName='/xl/worksheets/sheet2.xml' ContentType='application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml'/></Types>");
            string rel="<Relationships xmlns='http://schemas.openxmlformats.org/package/2006/relationships'>";
            WritePart(archive,"_rels/.rels",rel+"<Relationship Id='rId1' Type='"+relNs+"/officeDocument' Target='xl/workbook.xml'/></Relationships>");
            WritePart(archive,"xl/_rels/workbook.xml.rels",rel+
                "<Relationship Id='rId1' Type='"+relNs+"/worksheet' Target='worksheets/sheet1.xml'/>"+
                "<Relationship Id='rId2' Type='"+relNs+"/worksheet' Target='worksheets/sheet2.xml'/>"+
                "<Relationship Id='rId3' Type='"+relNs+"/styles' Target='styles.xml'/></Relationships>");
            WritePart(archive,"xl/workbook.xml","<workbook xmlns='"+sheetNs+"' xmlns:r='"+relNs+"'><sheets>"+
               "<sheet name='查询明细' sheetId='1' r:id='rId1'/><sheet name='核对依据' sheetId='2' r:id='rId2'/></sheets></workbook>");
            WritePart(archive,"xl/styles.xml","<styleSheet xmlns='"+sheetNs+"'>"+
               "<fonts count='2'><font><sz val='10'/><name val='Microsoft YaHei UI'/></font><font><b/><sz val='10'/><color rgb='FFFFFFFF'/><name val='Microsoft YaHei UI'/></font></fonts>"+
               "<fills count='4'><fill><patternFill patternType='none'/></fill><fill><patternFill patternType='gray125'/></fill>"+
               "<fill><patternFill patternType='solid'><fgColor rgb='FF153449'/></patternFill></fill>"+
               "<fill><patternFill patternType='solid'><fgColor rgb='FFF0F7FA'/></patternFill></fill></fills>"+
               "<borders count='1'><border/></borders><cellStyleXfs count='1'><xf numFmtId='0' fontId='0' fillId='0' borderId='0'/></cellStyleXfs>"+
               "<cellXfs count='4'>"+Style(0,0,false)+Style(1,2,false)+Style(0,3,false)+Style(0,0,true)+
               "</cellXfs><cellStyles count='1'><cellStyle name='Normal' xfId='0' builtinId='0'/></cellStyles></styleSheet>");
            Sheet(archive,snapshot,false);
            Sheet(archive,snapshot,true);
        }
    }
    static string Style(int font,int fill,bool wrap){
        return "<xf xfId='0' numFmtId='0' fontId='"+font+"' fillId='"+fill+"' borderId='0' applyFill='1' applyFont='1' applyAlignment='1'><alignment vertical='center' wrapText='"+(wrap?"1":"0")+"'/></xf>";
    }
    static void Sheet(ZipArchive archive,string[][] rows,bool evidence){
        int[] widths=evidence?new[]{31,82,98}:new[]{31,23,17,31,26,70,28,21,25,49,28,44,19,30};
        string[] labels=evidence?new[]{"条码","完整反馈","流程卡与实测依据"}:new[]{"条码","当前工序","是否已完成","下道工序","实测结果","报错摘要（完整反馈见核对依据）"}.Concat(extraHeaders).ToArray();
        using(var stream=archive.CreateEntry("xl/worksheets/sheet"+(evidence?"2":"1")+".xml").Open())
        using(var x=XmlWriter.Create(stream,new XmlWriterSettings{Encoding=new UTF8Encoding(false)})){
            x.WriteStartElement("worksheet",sheetNs);
            x.WriteRaw("<sheetViews><sheetView workbookViewId='0' showGridLines='0'><pane xSplit='1' ySplit='1' topLeftCell='B2' activePane='bottomRight' state='frozen'/></sheetView></sheetViews><cols>");
            for(int c=0;c<widths.Length;c++)x.WriteRaw("<col min='"+(c+1)+"' max='"+(c+1)+"' width='"+widths[c]+"' customWidth='1'/>");
            x.WriteRaw("</cols><sheetData>");
            for(int i=0;i<=rows.Length;i++){
                var a=i==0?labels:rows[i-1];
                var cells=i==0?labels:evidence?new[]{a[0],a[5],a.Last()}:new[]{a[0],a[1],a[2],a[3],a[4],Brief(a[5])}.Concat(a.Skip(6).Take(a.Length-7)).ToArray();
                int style=i==0?1:evidence?3:i%2==0?2:0;
                int height=i==0?25:20;
                if(evidence&&i!=0){
                    for(int c=1;c<cells.Length;c++){
                        int lines=cells[c].Split('\n').Sum(s=>1+s.Length*2/(widths[c]-8));
                        height=Math.Max(height,Math.Min(405,lines*17+4));
                    }
                }
                x.WriteRaw("<row r='"+(i+1)+"' ht='"+height+"' customHeight='1'>");
                for(int c=0;c<cells.Length;c++){
                    string value=cells[c]??"";
                    if(value.Length>32767)throw new InvalidDataException("单元格超出 Excel 长度上限，请改用 CSV。");
                    x.WriteRaw("<c r='"+(char)('A'+c)+(i+1)+"' s='"+style+"' t='inlineStr'><is><t xml:space='preserve'>");
                    x.WriteString(value);
                    x.WriteRaw("</t></is></c>");
                }
                x.WriteRaw("</row>");
            }
            x.WriteRaw("</sheetData><autoFilter ref='A1:"+(char)('A'+widths.Length-1)+(rows.Length+1)+"'/>");
            x.WriteEndElement();
        }
    }
}
