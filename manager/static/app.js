(()=>{'use strict';
const $=id=>document.getElementById(id);let token='',state=null,busy=false;
function notice(message,error=false){$('notice').textContent=message;$('notice').className='notice'+(error?' error':'');$('notice').hidden=!message}
async function api(path,body){let response;try{response=await fetch(path,{method:body?'POST':'GET',headers:{Authorization:'Bearer '+token,...(body?{'Content-Type':'application/json'}:{})},body:body?JSON.stringify(body):undefined,cache:'no-store'})}catch{throw Error('无法连接管理服务，请稍后刷新')}let data;try{data=await response.json()}catch{throw Error('管理服务响应异常')}if(response.status===401){$('auth').hidden=false;resetSysOnDisconnect();throw Error('管理密钥无效或未填写')}if(!response.ok)throw Error(data.message||'操作失败');return data}
function badge(id,text,kind){$(id).textContent=text;$(id).className='badge '+(kind||'')}
function fmtB(b){b=Number(b)||0;return b>=1048576?(b/1048576).toFixed(1)+' MB':b>=1024?(b/1024).toFixed(1)+' KB':b+' B'}
function fmtUp(s){s=Number(s)||0;let d=Math.floor(s/86400),h=Math.floor(s%86400/3600),m=Math.floor(s%3600/60);return (d?d+'天 ':'')+h+'小时 '+m+'分'}
function setMeter(id,pct,cls){let el=$(id);if(!el)return;let i=el.querySelector('i');if(!i)return;pct=Math.max(0,Math.min(100,Number(pct)||0));i.style.width=pct+'%';el.className='meter'+(cls?' '+cls:'')}
function setVal(id,text){let el=$(id);if(!el)return;if(el.textContent!==text){el.textContent=text;el.classList.remove('flash');void el.offsetWidth;el.classList.add('flash')}}
function renderSys(s){try{let d=s.sysinfo||s;let c=d.cpu||{},m=d.memory||{},w=d.wifi||{},e=d.ethernet||{},wan=d.wan||{},cn=d.connections||{};badge('sysBadge','实时采样','live');$('sysSample').textContent='采样时间：'+(d.sampled_at||'—');setVal('sysTemp',(c.temp_c!=null?c.temp_c+' °C':'—'));if(c.temp_c!=null){let te=$('sysTemp');te.style.color=c.temp_c>=75?'#cf3b3b':c.temp_c>=60?'#e07b39':'#167b55'}setMeter('sysCpuBar',c.usage0,c.usage0>=80?'hot':c.usage0>=50?'warn':'');setVal('sysCpu',(c.usage0!=null?'核0 '+c.usage0+'% / 核1 '+c.usage1+'%':'—'));setVal('sysLoad',(d.load?d.load.join(' / '):'—'));setVal('sysUptime',fmtUp(d.uptime_s));setVal('sysMem',(m.total_mb?('已用 '+m.used_mb+' / '+m.total_mb+' MB'):'—'));if(m.total_mb)setMeter('sysMemBar',m.used_mb*100/m.total_mb,m.used_mb*100/m.total_mb>=85?'hot':m.used_mb*100/m.total_mb>=65?'warn':'');setVal('sysMemAvail',(m.available_mb!=null?m.available_mb+' MB (缓存 '+(m.cached_mb||0)+' MB)':'—'));$('sysChip').textContent=w.chip||'—';setVal('sysWan4',wan.ipv4||'—');setVal('sysWan6',wan.ipv6||'—');setVal('sysConn',(cn.conntrack_total!=null?(cn.conntrack_total+' 条 (TCP '+cn.tcp+' / UDP '+cn.udp+')'):'—'));setVal('sysTraffic',(cn.wan_rx_bytes!=null?(fmtB(cn.wan_rx_bytes)+' / '+fmtB(cn.wan_tx_bytes)):'—'));let rows=[];for(const r of [w.radio2g,w.radio5g]){if(!r)continue;let tr=document.createElement('tr');let vals=[r.label,r.ssid||'—',(r.channel?('CH '+r.channel+' / '+(r.width||'—')):'—'),(r.freq_mhz?r.freq_mhz+' MHz / '+(r.txpower_dbm||'—')+' dBm':'—'),((r.clients||0)+' 台 / '+(r.noise_dbm||'—')+' dBm')];vals.forEach(v=>{let td=document.createElement('td');td.textContent=v;tr.append(td)});rows.push(tr)}let wt=$('sysWifi');wt.replaceChildren();rows.forEach(r=>wt.append(r));let prows=[];for(const p of (e.ports||[])){let tr=document.createElement('tr');let sp=p.up?(p.speed?((p.speed>=1000)?(p.speed/1000)+' Gbps':p.speed+' Mbps'):'已连接'):'—';let vals=[p.label,p.up?'在线':'离线',sp];vals.forEach(v=>{let td=document.createElement('td');td.textContent=v;tr.append(td)});prows.push(tr)}let pt=$('sysPorts');pt.replaceChildren();prows.forEach(r=>pt.append(r));let srows=[];for(const st of (d.storage||[])){let tr=document.createElement('tr');let vals=[st.mount,st.fs,st.total_kib+' KB',st.used_kib+' KB',st.avail_kib+' KB',st.use_pct];vals.forEach((v,idx)=>{let td=document.createElement('td');td.textContent=v;tr.append(td)});tr.className='sysrow';let last=document.createElement('td');let pct=parseInt(st.use_pct)||0;let meter=document.createElement('div');meter.className='meter'+(pct>=90?' hot':pct>=70?' warn':'');meter.style.width='70px';let bar=document.createElement('i');bar.style.width=pct+'%';meter.append(bar);last.append(meter);tr.append(last);srows.push(tr)}let stb=$('sysStorage');stb.replaceChildren();srows.forEach(r=>stb.append(r))}catch(err){badge('sysBadge','不可用','error')}}
async function loadSys(){try{renderSys(await api('/api/sysinfo'))}catch(error){badge('sysBadge','不可用','error')}}
let sysTimer=null;function openSys(){if(!$('sysPanel'))return;$('sysPanel').hidden=false;$('sysToggle').textContent='关闭面板';badge('sysBadge','实时采样','live');loadSys();if(sysTimer)clearInterval(sysTimer);sysTimer=setInterval(()=>{if(!document.hidden&&token&&!busy)loadSys()},1000)}
function closeSys(){if(sysTimer){clearInterval(sysTimer);sysTimer=null}$('sysPanel').hidden=true;$('sysToggle').textContent='打开面板';badge('sysBadge','未打开','')}
function toggleSys(){if($('sysPanel').hidden)openSys();else closeSys()}
$('sysToggle').addEventListener('click',toggleSys);
document.addEventListener('visibilitychange',()=>{if(document.hidden&&!$('sysPanel').hidden)closeSys()});
window.addEventListener('beforeunload',()=>{if(sysTimer)clearInterval(sysTimer)});
function resetSysOnDisconnect(){if(!$('sysPanel').hidden)closeSys()}
function controls(){document.querySelectorAll('button[data-plugin]').forEach(button=>{let p=state?.[button.dataset.plugin];button.disabled=busy||!p?.installed||!!state?.demo||(button.dataset.action==='start'?p.running:!p.running)});for(const [id,plugin]of [['mihomoAuto','mihomo'],['ztAuto','zerotier']])$(id).disabled=busy||!state?.[plugin]?.installed||!!state?.demo;$('capture').disabled=busy||!state?.mihomo?.running||!state?.routedMode||!!state?.demo;$('importSubscription').disabled=busy||!state?.mihomo?.installed||!!state?.demo;$('join').disabled=busy||!state?.zerotier?.running||!!state?.demo;$('dashboard').disabled=!state?.mihomo?.running||!!state?.demo;$('disableLAN').disabled=busy||!!state?.demo;document.querySelectorAll('[data-network-action]').forEach(b=>b.disabled=busy||!state?.zerotier?.running||!!state?.demo)}
const networkStates={OK:'已连接',ACCESS_DENIED:'等待授权',REQUESTING_CONFIGURATION:'正在获取配置',NOT_FOUND:'网络不存在',PORT_ERROR:'虚拟网卡异常',AUTHENTICATION_REQUIRED:'需要网络认证'};
function render(value){state=value;$('content').hidden=false;$('auth').hidden=true;$('demo').hidden=!value.demo;let m=value.mihomo,z=value.zerotier;
badge('mihomoBadge',!m.installed?'未安装':m.running?'运行中':'已停止',m.running?'ok':'');$('mihomoVersion').textContent=m.version||'—';$('mihomoMode').textContent=({rule:'规则',global:'全局',direct:'直连'})[m.mode]||'—';$('mihomoCapture').textContent=m.gatewayActive?'已接管':m.gatewayRequested?'等待核心':'未接管';$('mihomoAuto').checked=m.autostart;$('capture').checked=m.gatewayRequested;$('cnStatus').textContent=m.cnRoutes?'已配置国内 IPv4 绕过表':'未提供国内 IPv4 绕过表';
badge('ztBadge',!z.installed?'未安装':!z.running?'已停止':z.online?'在线':'正在连接',z.online?'ok':z.running?'wait':'');$('ztNode').textContent=z.nodeId||'—';$('ztVersion').textContent=z.version||'—';$('ztAuto').checked=z.autostart;let networks=z.networks||[];$('ztCount').textContent=networks.length;$('networkTable').hidden=!networks.length;$('noNetworks').hidden=!!networks.length;$('networks').replaceChildren();$('routeHint').textContent='';
for(const n of networks){let tr=document.createElement('tr'),name=document.createElement('td'),title=document.createElement('div'),id=document.createElement('code');title.textContent=n.name||'未命名网络';id.textContent=n.id;name.append(title,id);let status=document.createElement('td'),label=document.createElement('div'),ips=document.createElement('div');label.textContent=networkStates[n.status]||n.status;ips.className='ip';ips.textContent=(n.assignedAddresses||[]).join('\n')||'尚未分配地址';status.append(label,ips);let actions=document.createElement('td'),lan=document.createElement('button'),leave=document.createElement('button');lan.className='small';lan.textContent=n.id===z.gatewayNetworkId&&z.lanRequested?'当前 LAN 网关':'设为 LAN 网关';lan.dataset.networkAction='lan';lan.addEventListener('click',()=>mutate('/api/zerotier/lan',{enabled:true,networkId:n.id},'局域网网关设置已保存，请核对下方托管路由提示'));leave.className='small danger';leave.textContent='退出';leave.dataset.networkAction='leave';leave.addEventListener('click',()=>{if(confirm('退出网络 '+n.id+'？该网络的远程连接会断开。'))mutate('/api/zerotier/network',{action:'leave',networkId:n.id},'已退出网络')});actions.append(lan,leave);tr.append(name,status,actions);$('networks').append(tr);
if(n.id===z.gatewayNetworkId&&z.lanRequested){let addresses=(n.assignedAddresses||[]).map(x=>x.split('/')[0]);let match=(n.routes||[]).some(x=>x.target===value.lanNetwork&&addresses.includes(x.via));$('routeHint').textContent=match?'云端托管路由已指向本节点。':`请在 ZeroTier Central 配置托管路由：${value.lanNetwork} via ${addresses[0]||'本节点虚拟 IP'}。不要删除仍在使用的旧路由。`}}
$('lanStatus').textContent=z.lanActive?'局域网访问：已开启':z.lanRequested?'局域网访问：等待网络授权或接口就绪':'局域网访问：未开启';renderSubs(value);controls()}
async function refresh(silent=false){if(busy||!token)return;try{render(await api('/api/status'));if(!$('sysPanel').hidden)loadSys();if(!silent)notice('状态已更新')}catch(error){notice(error.message,true)}}
async function mutate(path,body,message){if(busy)return;busy=true;controls();try{let result=await api(path,body);render(await api('/api/status'));notice(result.count?`已导入 ${result.count} 个节点，请在 Mihomo 面板选择节点。`:message)}catch(error){notice(error.message,true)}finally{busy=false;controls()}}

/* ===== 增强:订阅管理 / 定时更新 / YAML编辑 ===== */
function renderSubs(value){
  let subs=value.subscriptions||[];let sch=value.subscriptionSchedule||{};
  $('subList').innerHTML=subs.length?subs.map((s,i)=>`<div> • [${i+1}] ${escapeHtml(s.url||'')} ${s.lastCount?` · 上次 ${s.lastCount} 节点`:''}${s.lastErr?' · <span class="danger">'+escapeHtml(s.lastErr)+'</span>':''}</div>`).join(''):'尚未保存订阅地址';
  $('subInfo').textContent=`共 ${subs.length} 个订阅`;
  $('subScheduleEnabled').checked=!!sch.enabled;
  if(sch.enabled!==undefined){$('subScheduleTime').value=String(sch.hour||0).padStart(2,'0')+':'+String(sch.minute||0).padStart(2,'0')}
  $('scheduleInfo').textContent=sch.lastRun?`上次 ${escapeHtml(sch.lastRun)}：${escapeHtml(sch.lastResult||'')}`:'';
}
function escapeHtml(s){return String(s).replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]))}

$('saveSubs').addEventListener('click',async()=>{
  let raw=$('subUrls').value.split('\n').map(x=>x.trim()).filter(Boolean);
  if(!raw.length){notice('请至少填写一个订阅 URL',true);return}
  for(let u of raw){if(!/^https?:\/\//.test(u)){notice('存在无效 URL：'+u,true);return}}
  await mutate('/api/subscriptions',{urls:raw},`已保存 ${raw.length} 个订阅地址`);
});
$('refreshSubs').addEventListener('click',async()=>{
  if(!confirm('从所有启用的订阅拉取最新节点并合并更新到 Mihomo？当前配置会自动校验，失败则回滚。'))return;
  if(busy)return;busy=true;controls();
  try{let result=await api('/api/subscription/refresh',{});
      render(await api('/api/status'));
      notice(result.warnings?`更新完成 ${result.count} 节点，但有部分失败：${result.warnings}`:`更新完成，共 ${result.count} 个节点`,!!result.warnings);
  }catch(error){notice(error.message,true)}finally{busy=false;controls()}
});
$('saveSchedule').addEventListener('click',async()=>{
  let enabled=$('subScheduleEnabled').checked;let time=$('subScheduleTime').value||'04:00';
  await mutate('/api/subscription/schedule',{enabled,time},enabled?`定时更新已保存：每天 ${time}`:'定时更新已关闭');
});
/* ===== 统一配置编辑器：增量(merge) + 最终配置(只读) ===== */
let cfgTab='merge';
function switchCfgTab(tab){
  cfgTab=tab;
  let isMerge=tab==='merge';
  $('tabMerge').classList.toggle('active',isMerge);$('tabFinal').classList.toggle('active',!isMerge);
  $('mergeEditor').hidden=!isMerge;$('yamlEditor').hidden=isMerge;
  $('mergeActions').hidden=!isMerge;$('finalActions').hidden=isMerge;
  $('configHint').textContent=isMerge
    ?'Mihomo 实际加载的是“最终配置”，由订阅源 + 这里的增量配置合成。改这里增删规则/代理组，订阅更新不会丢失。支持 prepend-rules / append-rules / rules / proxy-groups / dns 等深度合并（兼容 clash-verge）。'
    :'这是 Mihomo 真正加载的 mihomo.yaml（订阅源 + 增量配置的合成结果），只读。要修改请切回“增量配置”，否则订阅更新时会丢失。';
}
$('tabMerge').addEventListener('click',()=>switchCfgTab('merge'));
$('tabFinal').addEventListener('click',()=>{switchCfgTab('final');loadFinal();});
async function loadFinal(){
  if(busy||!token)return;busy=true;controls();
  try{let response=await fetch('/api/config/yaml',{headers:{Authorization:'Bearer '+token},cache:'no-store'});if(!response.ok)throw Error('加载最终配置失败');let result=await response.json();$('yamlEditor').value=result.yaml||''}
  catch(error){notice(error.message,true)}finally{busy=false;controls()}
}
$('refreshFinal').addEventListener('click',()=>loadFinal());
$('loadConfig').addEventListener('click',async()=>{
  if(busy)return;busy=true;controls();
  try{let response=await fetch('/api/merge',{headers:{Authorization:'Bearer '+token},cache:'no-store'});if(!response.ok)throw Error('加载增量配置失败');let result=await response.json();$('mergeEditor').value=result.merge||'';notice('增量配置已加载')}
  catch(error){notice(error.message,true)}finally{busy=false;controls()}
});
$('saveMerge').addEventListener('click',async()=>{
  let payload=$('mergeEditor').value;
  if(!payload.trim()){notice('增量配置内容为空',true);return}
  if(busy)return;busy=true;controls();
  try{
    let r1=await api('/api/config/merge',{payload});
    let r2=await api('/api/merge/apply',{});
    await render(await api('/api/status'));
    notice('已保存并应用：增量配置已合并到 Mihomo 并重载');
  }catch(error){notice(error.message,true)}finally{busy=false;controls()}
});

$('authForm').addEventListener('submit',async event=>{event.preventDefault();token=$('token').value.trim();try{render(await api('/api/status'));$('token').value='';notice('已连接工具箱')}catch(error){notice(error.message,true)}});
$('refresh').addEventListener('click',()=>refresh());document.querySelectorAll('button[data-plugin]').forEach(button=>button.addEventListener('click',()=>{let {plugin,action}=button.dataset;if(plugin==='zerotier'&&action!=='start'&&!confirm('此操作会断开通过 ZeroTier 建立的远程连接，继续吗？'))return;mutate('/api/service',{plugin,action},'服务操作已完成')}));
$('mihomoAuto').addEventListener('change',()=>mutate('/api/autostart',{plugin:'mihomo',enabled:$('mihomoAuto').checked},'自启设置已保存'));$('ztAuto').addEventListener('change',()=>mutate('/api/autostart',{plugin:'zerotier',enabled:$('ztAuto').checked},'自启设置已保存'));
$('capture').addEventListener('change',()=>{if($('capture').checked&&!confirm('启用后将接管 LAN 的 IPv4 流量。请先在 Mihomo 面板确认可用节点。继续吗？')){$('capture').checked=false;return}mutate('/api/mihomo/gateway',{enabled:$('capture').checked},'接管设置已保存')});
$('subscriptionForm').addEventListener('submit',event=>{event.preventDefault();let url=$('subscription').value.trim();if(!/^https?:\/\//.test(url)){notice('请输入 HTTP 或 HTTPS 订阅 URL',true);return}mutate('/api/subscription',{url},'订阅已保存');$('subscription').value=''});
$('joinForm').addEventListener('submit',event=>{event.preventDefault();let networkId=$('network').value.trim();if(!/^[a-f0-9]{16}$/i.test(networkId)){notice('请输入完整的 16 位 Network ID',true);return}mutate('/api/zerotier/network',{networkId,action:'join'},'加入请求已提交，请在 ZeroTier Central 授权节点')});
$('disableLAN').addEventListener('click',()=>mutate('/api/zerotier/lan',{enabled:false},'局域网访问已关闭'));
$('dashboard').addEventListener('click',()=>{let target=new URL(state.mihomo.dashboard);if(target.hostname!==location.hostname||target.port!=='9090'||target.protocol!=='http:')return;$('coreAddress').textContent=target.origin;$('coreFrame').src=target.href;$('dashboardCard').hidden=false;$('dashboardCard').scrollIntoView({behavior:'smooth'})});$('closeDashboard').addEventListener('click',()=>{$('dashboardCard').hidden=true;$('coreFrame').removeAttribute('src')});
$('copyToken').addEventListener('click',async()=>{try{await navigator.clipboard.writeText(token);notice('管理密钥已复制')}catch{let input=document.createElement('textarea');input.value=token;document.body.append(input);input.select();let ok=document.execCommand('copy');input.remove();notice(ok?'管理密钥已复制':'浏览器不允许复制，请使用安装时保存的管理密钥',!ok)}});
refresh(true);setInterval(()=>{if(!document.hidden)refresh(true)},10000);
})();
