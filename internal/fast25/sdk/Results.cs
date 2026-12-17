using System;

namespace Mes.Fast19
{
    public sealed class FlowCard
    {
        public readonly string Barcode, Current, Next, Evidence, Material, RequiredMold, WorkOrder, PlanDate;
        public readonly bool? Completed;
        public readonly RouteContext Context;
        public string NextMode { get { return Stations.ModeFor(Next); } }
        internal readonly string Origin;
        internal FlowCard(string origin, string requested, string[] data)
        {
            if (data == null || (data.Length != 9&&data.Length!=10) || data[8] != requested)
                throw new InvalidOperationException("流程卡与请求条码不一致或字段缺失");
            Origin = origin;
            Barcode = requested;
            Current = data[0];
            Completed = data[1] == "是" ? (bool?)true : data[1] == "否" ? (bool?)false : null;
            Next = data[2];
            Evidence = data[3];
            Material = data[4];
            RequiredMold = data[5];
            WorkOrder = data[6];
            PlanDate = data[7];
            if(data.Length==10)Context=new System.Web.Script.Serialization.JavaScriptSerializer().Deserialize<RouteContext>(data[9]);
        }
    }

    public enum ProbeStatus { ScanAccepted, Rejected, DirectionRequired, TaskFound, NoTask }
    public sealed class ProbeResult
    {
        public readonly string Barcode, Station, Message, Evidence;
        public readonly ProbeStatus Status;
        public bool NeedsRefresh { get { return Evidence.Contains("[需刷新]"); } }

        internal ProbeResult(FlowCard card, string[] data)
        {
            if (data == null || data.Length != 3 || data[1] == null || data[2] == null)
                throw new InvalidOperationException("反馈字段缺失");
            Barcode = card.Barcode;
            Station = card.Next;
            Message = data[1];
            Evidence = data[2];
            switch (data[0])
            {
                case "是": Status = ProbeStatus.ScanAccepted; break;
                case "否": Status = Message.Contains("【85087】") ?
                    ProbeStatus.DirectionRequired : ProbeStatus.Rejected; break;
                case "无需实测": Status = ProbeStatus.NoTask; break;
                case "已查派工任务": Status = ProbeStatus.TaskFound; break;
                default: throw new InvalidOperationException("无法解析 MES 反馈");
            }
        }
    }
}
