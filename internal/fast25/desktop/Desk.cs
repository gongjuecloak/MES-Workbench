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
    WebView2 web=new WebView2();
    const string waiting="待重测（未扫码）";
    const string transient="[扫码前可重试]";
    TextBox input=new TextBox();
    NumericUpDown parallel=new NumericUpDown();
    bool signedIn;
    ProgressBar meter;
    TextBox detail=new TextBox();
    Button go=new Button(),save=new Button(),cancel=new Button();
    Label info=new Label(),summary=new Label();
    sealed class ResultGrid : DataGridView { public ResultGrid(){DoubleBuffered=true;} }
    DataGridView grid=new ResultGrid();
    Button excel=new Button();
    System.Web.Script.Serialization.JavaScriptSerializer json=new System.Web.Script.Serialization.JavaScriptSerializer();
    readonly Settings config;
    readonly string host;
    bool busy,stop,ready,broken;
    string[] headers={
        "条码","当前工序","是否已完成","下道工序","实测结果","报错提示"
    };
    static Settings LoadDesktopSettings(string origin){
        using(var stream=Assembly.GetExecutingAssembly().GetManifestResourceStream("desktop-defaults.json")){
            if(stream!=null)using(var reader=new StreamReader(stream,Encoding.UTF8)){
                var opts=Settings.FromJson(reader.ReadToEnd());
                if(origin=="http://192.168.30.31")opts.Origin=origin;
                return opts;
            }
        }
        return new Settings{Origin=origin,EnableProbe=false,Parallelism=6}.ValidatedCopy();
    }
    const string direction="需选择升阶方向";
    static string ResultLabel(string[] a){
        return a[0]=="是"?"✓ 扫码通过":a[1].Contains("【85087】")?direction:"✗ 不可";
    }
    static string ResultHint(string[] a){
        return ResultLabel(a)==direction?"存在多个升阶方向【85087】 · "+a[1]:a[1];
    }
}
