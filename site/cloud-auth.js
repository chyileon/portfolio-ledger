// ================= 云端鉴权与审批门 =================
// 仅当页面带 wb-cloud-config meta 时启用（沙箱发布版）。
// 生产同源版没有该 meta，整段逻辑不介入，行为与改造前完全一致。

// 界面闸门：login（未登录）/ pending（待审批）/ rejected（被拒绝）/ app（正常）
function gate(state, detail){
  const box = $('authGate');
  if (!box) return;
  const appEls = ['viewtabs','viewCost','viewDetail','footCost','footDetail'];
  if (state === 'app') {
    box.classList.add('hidden');
    box.innerHTML = '';
    appEls.forEach(id => { const el = $(id); if (el) el.classList.remove('gated'); });
    return;
  }
  appEls.forEach(id => { const el = $(id); if (el) el.classList.add('gated'); });

  let html = '';
  if (state === 'login') {
    html = `
      <div class="gate-card">
        <div class="gate-title">需要登录</div>
        <div class="gate-desc">本应用仅对授权用户开放，请先使用 WorkBuddy 账号登录。</div>
        <button class="btn btn-primary gate-btn" id="gateLogin">使用 WorkBuddy 登录</button>
        <div class="gate-err" id="gateErr"></div>
      </div>`;
  } else if (state === 'pending') {
    const name = (detail && detail.display_name) || '';
    html = `
      <div class="gate-card">
        <div class="gate-title">等待管理员审批</div>
        <div class="gate-desc">
          ${name ? esc(name) + '，' : ''}你的访问申请已提交，管理员批准后即可查看数据。
          <br>审批通过后刷新页面即可进入，无需重新登录。
        </div>
        <button class="btn gate-btn" id="gateRefresh">刷新状态</button>
        <button class="btn gate-btn" id="gateLogout">退出登录</button>
      </div>`;
  } else if (state === 'rejected') {
    html = `
      <div class="gate-card">
        <div class="gate-title">访问未获批准</div>
        <div class="gate-desc">你的访问申请未通过，如有疑问请联系管理员。</div>
        <button class="btn gate-btn" id="gateLogout">退出登录</button>
      </div>`;
  }
  box.innerHTML = html;
  box.classList.remove('hidden');

  const lb = $('gateLogin'), rf = $('gateRefresh'), lo = $('gateLogout');
  if (lb) lb.onclick = startCloudLogin;
  if (rf) rf.onclick = checkAccess;
  if (lo) lo.onclick = doCloudLogout;
}

function gateError(msg){
  const el = $('gateErr');
  if (el) { el.textContent = msg; el.style.display = 'block'; }
}

// 初始化云客户端（必须在脚本加载后）
function initCloud(){
  if (!CLOUD_CFG) return false;
  if (typeof WorkBuddyCloud === 'undefined') {
    // SDK 未加载：退回手工 token
    console.warn('[cloud] SDK 未加载，回退到 token 模式');
    return false;
  }
  cloudClient = WorkBuddyCloud.createWorkBuddyCloud({
    endpoint: CLOUD_CFG.endpoint,
    publishableKey: CLOUD_CFG.publishableKey,
    oauthRelayBaseUrl: CLOUD_CFG.oauthRelayBaseUrl,
  });
  return true;
}

// 发起登录：必须同标签页跳转，PKCE 凭证存在 sessionStorage
async function startCloudLogin(){
  if (!cloudClient) { gateError('云服务未就绪，请刷新页面重试。'); return; }
  try {
    const back = new URL(location.href);
    back.pathname = '/';                       // 必须是站点根，静态站无 history fallback
    for (const k of ['code','state','provider']) back.searchParams.delete(k);
    // 保留 sharecode 等业务参数，登录后还能回到同一入口

    const { data, error } = await cloudClient.auth.signInWithOAuth({
      provider: 'workbuddy',
      redirectTo: back.toString(),
    });
    if (error) { gateError(error.message || '登录发起失败'); return; }
    location.assign(data.url);
  } catch (e) {
    gateError('登录发起失败：' + (e && e.message ? e.message : e));
  }
}

async function doCloudLogout(){
  try { if (cloudClient) await cloudClient.auth.signOut(); } catch (e) {}
  cloudSession = null;
  accessState = null;
  gate('login');
}

// 校验回调 / 恢复会话，然后查审批状态
async function bootstrapCloud(){
  if (!initCloud()) return false;

  const url = new URL(location.href);
  const hasCb = url.searchParams.has('code') || url.searchParams.has('error');

  if (hasCb) {
    const provider = url.searchParams.get('provider');
    if (provider && provider !== 'workbuddy') {
      gate('login'); gateError('授权回调缺少有效的登录方式，请重新登录。');
      return true;
    }
    try {
      const { data: session, error } = await cloudClient.auth.handleWorkBuddyCallback();
      if (error) {
        gate('login'); gateError(error.message || '登录失败');
        return true;
      }
      if (session) {
        for (const k of ['code','state','provider']) url.searchParams.delete(k);
        history.replaceState(null, '', `${url.pathname}${url.search}${url.hash}`);
        cloudSession = session;
      }
    } catch (e) {
      gate('login'); gateError('登录校验失败：' + (e && e.message ? e.message : e));
      return true;
    }
  }

  if (!cloudSession) {
    try {
      const { data } = await cloudClient.auth.getSession();
      cloudSession = data || null;
    } catch (e) { cloudSession = null; }
  }

  if (!cloudSession) { gate('login'); return true; }

  await checkAccess();
  return true;
}

// 查自己的审批状态，决定进应用还是继续等待
async function checkAccess(){
  try {
    const tok = await currentToken();
    if (!tok) { gate('login'); return; }
    const resp = await fetch(API_BASE + '/api/v1/access/me', {
      headers: { 'Authorization': 'Bearer ' + tok },
    });
    if (resp.status === 401) { cloudSession = null; gate('login'); return; }
    if (!resp.ok) {
      gate('pending');
      gateError('状态查询失败（HTTP ' + resp.status + '），请稍后重试。');
      return;
    }
    const j = await resp.json();
    accessState = j.data || j;
    const st = accessState.status;
    if (accessState.approved) {
      gate('app');
      await enterApp();
    } else if (st === 'rejected' || st === 'revoked') {
      gate('rejected');
    } else {
      gate('pending', accessState);
    }
  } catch (e) {
    gate('pending');
    gateError('网络异常：' + (e && e.message ? e.message : e));
  }
}

// 审批通过后进入应用
async function enterApp(){
  const code = urlCode();
  await loadCost();
  startAutoRefresh();
  if (code && DONE.cost) {
    const h = RAW.find(x => x.code === code);
    openStock(code, h ? h.name : code, true);
    history.replaceState({code}, '', '?code=' + encodeURIComponent(code));
  } else {
    history.replaceState({code:''}, '', location.pathname);
  }
}

// 顶部显示当前登录者并提供退出
function renderUserChip(detail){
  const chip = $('userChip');
  if (!chip) return;
  const name = (detail && detail.display_name) || '已登录';
  chip.textContent = name;
  chip.title = '点击退出登录';
  chip.classList.remove('hidden');
  chip.onclick = doCloudLogout;
}


// ================= 启动 =================
(async function main(){
  // 云端模式：先过登录与审批门
  if (CLOUD_CFG) {
    const handled = await bootstrapCloud();
    if (handled) {
      authReady = true;
      if (cloudSession && accessState && accessState.approved) renderUserChip(accessState);
      return;
    }
  }
  // 本机 token 模式：原有逻辑不变
  if(!getToken()){ needToken(); return; }
  const code = urlCode();
  await loadCost();
  startAutoRefresh();
  if(code && DONE.cost){
    const h = RAW.find(x=>x.code===code);
    history.replaceState({code}, '', '?code=' + encodeURIComponent(code));
    openStock(code, h ? h.name : code, true);
  }else{
    history.replaceState({code:''}, '', location.pathname);
  }
})();
