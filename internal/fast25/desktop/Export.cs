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
    void Save(){
        {
            string file=Path.Combine(AppDomain.CurrentDomain.BaseDirectory,"下道工序_"+DateTime.Now.ToString("yyyyMMdd_HHmmss_fff")+".csv");
            try{
                using(var f=new StreamWriter(file,false,new UTF8Encoding(true))){
                    f.WriteLine(string.Join(",",headers.Concat(extraHeaders))+",核对依据与重试过程");
                    foreach(DataGridViewRow r in grid.Rows)f.WriteLine(string.Join(",",r.Cells.Cast<DataGridViewCell>().Select(c=>Convert.ToString(c.Value)).Concat(new[]{Convert.ToString(r.Tag).Trim()}).Select(v=>{var t=v;return "\""+(System.Text.RegularExpressions.Regex.IsMatch(t,@"^[=+\-@]")?"'":"")+t.Replace("\"","\"\"")+"\"";})));
                }
            }
            catch(Exception e){
                info.Text=e.Message;
                return;
            }
            info.Text="已导出到 "+file;
        }
    }

}
