using System;
using Mes.Fast19;

class Contracts
{
    static int checks;
    static void Check(bool ok)
    {
        if (!ok) throw new Exception("Contract check failed at " + (checks + 1));
        checks++;
    }

    static void Denied(Action operation)
    {
        try { operation(); }
        catch (ArgumentException) { checks++; return; }
        catch (InvalidOperationException) { checks++; return; }
        throw new Exception("Unexpected acceptance at " + (checks + 1));
    }

    static void Main()
    {
        const string sn = "DEMO0001";
        const string host = "https://mes.example.org";
        const string file = "obj/settings-test.json";
        System.IO.File.WriteAllText(file,"{\"Origin\":\"https://mes.example.org\",\"EnableProbe\":false,\"Parallelism\":2}");
        Check(Settings.Load(file).Parallelism == 2 && !Settings.Load(file).EnableProbe);
        System.IO.File.WriteAllText(file,"{\"Origin\":\"https://mes.example.org\",\"EnableProbe\":\"true\"}");
        try { Settings.Load(file); throw new Exception("Invalid flag accepted"); }
        catch (System.IO.InvalidDataException) { checks++; }
        var config = new Settings { Origin = host + "/" };
        var snapshot = config.ValidatedCopy();
        Check(snapshot.Origin == host && !snapshot.EnableProbe);
        config.EnableProbe = true;
        Denied(() => config.ValidatedCopy());
        config.EmployeeId = "EMP0000";
        config.EmployeeName = "测试员工";
        Check(config.ValidatedCopy().EnableProbe && !snapshot.EnableProbe);
        Denied(() => new Settings {Origin = host + "/login"}.ValidatedCopy());
        Denied(() => new Settings {Origin = "file:///test"}.ValidatedCopy());
        Denied(() => new Settings {Origin = host,Parallelism = 0}.ValidatedCopy());
        Check(Stations.ModeFor("品检接收") == "dispatch");
        Check(Stations.ModeFor("预型自检") == "inspect");
        Check(Stations.ModeFor("预型自检（候选）") == null);
        Check(Stations.ModeFor("成型整理（可选）") == "report");
        Check(Stations.ModeFor("未配置接收") == null);
        Check(Stations.ModeFor("撥交給實验室（可选）") == null);
        Denied(() => Stations.PathFor("typo"));
        MesPage.Validate("card",sn,"",false);
        MesPage.Validate("recv",sn,"胶合接收",true);
        Denied(() => MesPage.Validate("recv",sn,"胶合接收",false));
        Denied(() => MesPage.Validate("inspect",sn,"品检接收",true));
        Denied(() => MesPage.Validate("card","EMP0000","",false));
        var row = new[]{"成型移转","是","胶合接收","demo","PART01","—","ORDER01","2026-01-01",sn};
        var card = new FlowCard(host,sn,row);
        Check(card.Completed == true && card.NextMode == "recv" && card.WorkOrder == "ORDER01");
        Denied(() => new FlowCard(host,"DEMO0002",row));
        row[1] = "未确认";
        Check(new FlowCard(host,sn,row).Completed == null);
        Check(new ProbeResult(card,new[]{"否","【85087】","demo"}).Status == ProbeStatus.DirectionRequired);
        Check(new ProbeResult(card,new[]{"否","【82361】","demo"}).Status == ProbeStatus.Rejected);
        Check(new ProbeResult(card,new[]{"是","demo","[需刷新]"}).NeedsRefresh);
        Denied(() => new ProbeResult(card,new[]{"未知","demo","demo"}));
        Console.WriteLine("PASS: " + checks + " contract checks");
    }
}
