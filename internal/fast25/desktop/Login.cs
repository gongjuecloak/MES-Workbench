using System;
using System.Threading.Tasks;

internal partial class Desk {
    // Read only presentation state. A hidden modal template is not a challenge.
    const string LoginStateScript=@"(()=>{
        const visible=x=>!!x&&!!x.getClientRects().length&&getComputedStyle(x).visibility!=='hidden'&&getComputedStyle(x).display!=='none';
        const any=s=>Array.from(document.querySelectorAll(s)).some(visible);
        if(location.pathname!=='/login')return 'navigation';
        if(any('.el-message--error,.el-form-item__error'))return 'error';
        if(any('.verifybox,.verify-bar-area,.el-dialog[aria-modal=true],.el-overlay-dialog .el-dialog'))return 'challenge';
        const fields=s=>Array.from(document.querySelectorAll(s)).filter(visible);
        const tenants=fields('input[placeholder=请输入租户名称]');
        if(tenants.length!==1||!tenants[0].value.trim())return 'loading';
        if(tenants[0].value.trim()!=='carbotec-vn')return 'tenant';
        const names=fields('input[placeholder=请输入用户名]');
        const keys=fields('input[type=password][placeholder=请输入密码]');
        const buttons=fields('button').filter(b=>b.innerText.replace(/\s+/g,'')==='登录');
        if(names.length!==1||keys.length!==1||buttons.length!==1||names[0].disabled||keys[0].disabled||buttons[0].disabled||buttons[0].classList.contains('is-loading'))return 'loading';
        return 'ready';
    })()";
    async Task LoginOnPage(WorkRequest request){
        if(host!="http://192.168.30.31"&&!new Uri(host).IsLoopback)
            throw new InvalidOperationException();
        if(String.IsNullOrWhiteSpace(request.account)||String.IsNullOrEmpty(request.password))throw new InvalidOperationException();
        loginRequired=false;
        pageIssue="";
        web.CoreWebView2.Navigate(host+card);
        bool attempted=false;
        int stable=0;
        for(int i=0;i<165&&!broken&&!aborted;i++){
            await Task.Delay(100);
            if(signedIn)return;
            var source=web.Source;
            if(source==null||source.GetLeftPart(UriPartial.Authority)!=host||source.AbsolutePath!="/login")continue;
            string phase;
            try{phase=await web.ExecuteScriptAsync(LoginStateScript);}
            catch(InvalidOperationException){continue;}
            if(aborted||signedIn)return;
            if(phase=="\"challenge\""){pageIssue="MES 网页要求额外验证，工作台仍已登录。条码查询已暂停。";break;}
            if(phase=="\"error\""){pageIssue="MES 网页显示登录或表单错误，工作台登录仍有效。条码查询已暂停。";break;}
            if(phase=="\"tenant\""){pageIssue="MES 网页租户与所选正式库不一致，已停止页面登录。";break;}
            if(attempted)continue;
            if(phase!="\"ready\""){stable=0;continue;}
            if(++stable<2)continue;
            attempted=true;
            var action=@"(function(site,user,pass,tenant){
                if(location.origin!==site||location.pathname!=='/login'||window.top!==window)return false;
                const visible=x=>x&&x.getClientRects().length&&getComputedStyle(x).visibility!=='hidden';
                const find=sel=>Array.from(document.querySelectorAll(sel)).filter(visible);
                const names=find('input[placeholder=请输入用户名]');
                const keys=find('input[type=password][placeholder=请输入密码]');
                const tenants=find('input[placeholder=请输入租户名称]');
                const buttons=find('button').filter(b=>b.innerText.replace(/\s+/g,'')==='登录');
                if(names.length!==1||keys.length!==1||buttons.length!==1||tenants.length!==1)return false;
                const input=names[0],pwd=keys[0],btn=buttons[0];
                if(input.form!==pwd.form||tenants[0].value.trim()!==tenant||input.disabled||pwd.disabled||btn.disabled)return false;
                const remember=Array.from(document.querySelectorAll('input[type=checkbox]')).find(x=>x.closest('label')?.innerText.includes('记住我'));
                if(remember?.checked)remember.click();
                if(remember?.checked)return false;
                const put=(el,s)=>{el.focus();el.value=s;el.dispatchEvent(new Event('input',{bubbles:true}));el.dispatchEvent(new Event('change',{bubbles:true}));el.blur()};
                put(input,user);put(pwd,pass);
                if(input.value!==user||pwd.value!==pass||location.origin!==site||location.pathname!=='/login')return false;
                btn.click();return true;
            })("+json.Serialize(host)+","+json.Serialize(request.account)+","+json.Serialize(request.password)+","+json.Serialize("carbotec-vn")+")";
            request.password=null;
            var sent=await web.ExecuteScriptAsync(action);
            action=null;
            if(sent=="false"){pageIssue="MES 登录表单尚未就绪，未提交页面登录。";break;}
        }
        if(aborted||broken)throw new InvalidOperationException();
        if(signedIn)return;
        if(pageIssue=="")pageIssue=attempted?"工作台已登录，MES 网页尚未确认登录。请稍后点击查询重新核对。":"工作台已登录，MES 登录表单未加载完成。请检查内网连接。";
        RequireLogin();
        if(web.Source!=null&&web.Source.AbsolutePath=="/login"){
            await web.ExecuteScriptAsync("(()=>{const x=document.querySelector('input[type=password]');if(x){x.value='';x.dispatchEvent(new Event('input',{bubbles:true}))}})()");
        }
    }
}
