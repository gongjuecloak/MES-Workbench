using System;
using System.IO;
using System.Text;
using System.Text.RegularExpressions;
using System.Web.Script.Serialization;

namespace Mes.Fast19
{
    // Do not store passwords or browser data here. Only the MES origin is required for reads.
    public sealed class Settings
    {
        public string Origin { get; set; }
        public string EmployeeId { get; set; }
        public string EmployeeName { get; set; }
        public bool EnableProbe { get; set; }
        public int Parallelism { get; set; }

        public Settings() { Parallelism = 4; }

        public static Settings Load(string file)
        {
            if (!File.Exists(file))
                throw new FileNotFoundException("请将 mes.example.json 复制为 mes.json 并填写 MES 地址。");
            return FromJson(File.ReadAllText(file, Encoding.UTF8));
        }
        internal static Settings FromJson(string text)
        {
            var serializer = new JavaScriptSerializer();
            var raw = serializer.Deserialize<System.Collections.Generic.Dictionary<string,object>>(text);
            if (raw == null) throw new InvalidDataException("mes.json 为空");
            foreach (var pair in raw)
            {
                var property = typeof(Settings).GetProperty(pair.Key);
                if (property == null || !property.PropertyType.IsInstanceOfType(pair.Value))
                    throw new InvalidDataException("配置字段名称或类型有误 " + pair.Key);
            }
            var value = serializer.ConvertToType<Settings>(raw);
            if (value == null) throw new InvalidDataException("mes.json 为空");
            return value.ValidatedCopy();
        }

        internal Settings ValidatedCopy()
        {
            Uri uri;
            if (!Uri.TryCreate(Origin, UriKind.Absolute, out uri) ||
                (uri.Scheme != "https" && uri.Scheme != "http") ||
                uri.UserInfo != "" || uri.AbsolutePath != "/" || uri.Query != "" || uri.Fragment != "" ||
                uri.Host.EndsWith(".invalid", StringComparison.OrdinalIgnoreCase))
                throw new ArgumentException("请填写 MES 根地址，只包含协议、主机和端口。");
            if (Parallelism < 1 || Parallelism > 12)
                throw new ArgumentException("Parallelism 范围为 1 到 12。");
            if (EnableProbe && (!Regex.IsMatch(EmployeeId ?? "", @"\AEMP[0-9]{1,20}\z") ||
                String.IsNullOrWhiteSpace(EmployeeName) || EmployeeName.Length > 50 ||
                EmployeeName.Trim() != EmployeeName || Regex.IsMatch(EmployeeName, @"[\r\n\t]")))
                throw new ArgumentException("开启实测需要有效的责任工号和姓名。");
            var copy = (Settings)MemberwiseClone();
            copy.Origin = uri.GetLeftPart(UriPartial.Authority);
            if (!EnableProbe) copy.EmployeeName = copy.EmployeeId = "";
            return copy;
        }
    }
}
