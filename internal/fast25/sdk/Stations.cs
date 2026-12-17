using System;
using System.Collections.Generic;

namespace Mes.Fast19
{
    // Central allowlist. Add a verified normal-page station here, then add a test.
    public static class Stations
    {
        private static readonly Dictionary<string,string> Modes = new Dictionary<string,string>
        {
            { "品检接收", "dispatch" }, { "入模成型", "mold" }, { "成型整理", "report" }, { "裁切报工", "report" },
            { "胶合接收", "recv" }, { "成型接收", "recv" }, { "补磨接收", "recv" },
            { "成型移转", "move" }, { "胶合移转", "move" },
            { "成型水检", "inspect" }, { "成型品检", "inspect" }, { "粗胚检验", "inspect" },
            { "胶合配重", "inspect" }, { "胶合总重", "inspect" }, { "胶合品检", "inspect" },
            { "XRAY检验", "inspect" }, { "预型自检", "inspect" }
        };

        public static string Clean(string name) {
            return (name ?? "").Replace("（可选）", "").Replace("預","预").Replace("檢","检")
                .Replace("驗","验").Replace("報","报").Replace("膠","胶").Replace("補","补")
                .Replace("轉","转").Replace("粗坯","粗胚").Replace("-","").Replace(" ","").Trim();
        }
        internal static readonly Dictionary<string,string> ProcessCodes=new Dictionary<string,string>{
            {"粗胚检验","PROC-262"},{"XRAY检验","PROC-266"},{"成型水检","PROC-202"},
            {"入模成型","PROC-199"},{"预型自检","PROC-196"},{"成型整理","PROC-260"},
            {"胶合配重","PROC-282"},{"胶合接收","PROC-284"},{"品检接收","PROC-299"},{"补磨接收","PROC-290"}
        };
        public static string ModeFor(string station)
        {
            string mode;
            return Modes.TryGetValue(Clean(station), out mode) ? mode : null;
        }

        public static string PathFor(string mode)
        {
            switch (mode)
            {
                case "card": return "/trc/scanTraceability";
                case "parents": return "/project/BOM/bom-tree";
                case "orders": return "/pmc/productionOrderManagement/workOrder";
                case "route": return "/project/routing/route";
                case "defaultRoute": return "/mdm/materialMaster/material";
                case "workplace": return "/project/routing/route-process/process";
                case "lookup": return "/eam/moldManage/mold-product";
                case "dispatch": return "/mes/taskDispatch/processTaskList";
                case "inspect": return "/qms/inProcessQualityControl/process-inspection-task";
                case "mold": return "/mes/productionReporting/molding-bind-order";
                case "report": return "/mes/productionReporting/production-report";
                case "recv":
                case "move": return "/mes/stationPassingManagement/process-transfer";
                default: throw new ArgumentException("未注册的页面模式", "mode");
            }
        }
        public static bool IsRead(string mode)
        {
            return mode == "card" || mode == "lookup" || mode == "dispatch" || IsRouteLookup(mode);
        }
        public static bool IsRouteLookup(string mode){
            return mode=="parents"||mode=="orders"||mode=="route"||mode=="defaultRoute"||mode=="workplace";
        }
    }
}
