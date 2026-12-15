const TKEY = 'wb_cost_token';
const API_COST   = '/api/v1/account-holdings';
const API_TRADES = '/api/v1/trades';
const API_TAX    = '/api/v1/tax-lots';

const $ = id => document.getElementById(id);
const esc = s => String(s==null?'':s).replace(/[&<>"']/g, c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const fmt = n => (n==null||isNaN(n))?'—':Number(n).toLocaleString('zh-CN',{maximumFractionDigits:2,minimumFractionDigits:2});
const fmtQty = n => (n==null||isNaN(n))?'—':Number(n).toLocaleString('zh-CN');
const pct = n => (n==null||isNaN(n))?'—':(n>0?'+':'')+(n*100).toFixed(2)+'%';
const cls = n => n>0?'up':(n<0?'down':'flat');

let CUR = 'cost';
const DONE = {cost:false, detail:false};

// ===== 鉴权 =====
function getToken(){ return localStorage.getItem(TKEY)||''; }
function needToken(){
  $('tokenbar').classList.add('show');
  $('costLoading').style.display='none';
  $('dLoading').style.display='none';
}
function showErr(m){ $('err').textContent=m; $('err').style.display='block'; }
function clearErr(){ $('err').style.display='none'; }

async function fetchJSON(url){
  const resp = await fetch(url, {headers:{'Authorization':'Bearer '+getToken()}});
  if(resp.status===401){ localStorage.removeItem(TKEY); throw new Error('AUTH'); }
  if(!resp.ok) throw new Error('HTTP '+resp.status+' '+(await resp.text()).slice(0,140));
  const j = await resp.json();
  return j.data || j;
}
function handleAuth(e){
  if(e.message==='AUTH'){ needToken(); showErr('Token 无效或已过期，请重新输入。'); return true; }
  return false;
}

// ================= 视图切换 =================
// URL 路由：持仓列表 = / ，个股详情 = /?code=600519
// 用 history.pushState 记录，刷新与前进/后退都能还原视图。

// 当前 URL 对应的股票代码（空=持仓列表）
function urlCode(){
  return new URLSearchParams(location.search).get('code') || '';
}

// 更新地址栏（不触发页面重载）；code 为空则回到持仓列表地址
function syncURL(code, replace){
  const url = code ? ('?code=' + encodeURIComponent(code)) : location.pathname;
  if(replace) history.replaceState({code: code||''}, '', url);
  else history.pushState({code: code||''}, '', url);
}

function setView(v){
  CUR = v;
  $('viewCost').style.display   = v==='cost'   ? 'block' : 'none';
  $('viewDetail').style.display = v==='detail' ? 'block' : 'none';
  $('footCost').style.display   = v==='cost'   ? 'block' : 'none';
  $('footDetail').style.display = v==='detail' ? 'block' : 'none';
  $('tabCost').classList.toggle('active', v==='cost');
  $('tabStock').classList.toggle('active', v==='detail');
  $('pageTitle').textContent    = v==='cost' ? '📊 持仓成本' : '📄 股票详情';
  clearErr();
  if(v==='cost'){
    $('stamp').textContent = DONE.cost ? COST_STAMP : '';
    if(!DONE.cost) loadCost();
  }else{
    $('stamp').textContent = DONE.detail ? DSTAMP : '';
  }
}

// ================= 视图一：持仓成本 =================
let RAW = [], ACCTS = [], VIEW = 'merged', ACCT = '', SORT = {key:'hold_rate', dir:-1}, QUERY = '';
let COST_STAMP = '';

// 账户分组：东北与东北融为同一资金池，统一显示为「东北系」
function ACCT_GROUP(name){
  return (name==='东北'||name==='东北融') ? '东北系' : name;
}
// 分组后的账户列表（保持原顺序）
function accounts(){
  const out=[];
  for(const h of RAW){ const g=ACCT_GROUP(h.account); if(!out.includes(g)) out.push(g); }
  return out;
}
// 取某分组下的原始持仓行
function rowsOfGroup(g){
  return RAW.filter(h=>ACCT_GROUP(h.account)===g);
}

// 融资负债：账户级口径，直接取 TZZB 推送值，不逐票分摊
// 传 acctName 则只取该账户；不传则汇总全部账户
function acctLiability(acctName){
  // acctName 可能是分组名（东北系），按分组匹配原始账户
  const src = acctName
    ? ACCTS.filter(a=>ACCT_GROUP(a.account)===ACCT_GROUP(acctName))
    : ACCTS;
  return src.reduce((s,a)=>s+(a.total_liability||0),0);
}

function mergedRows(){
  const m = new Map();
  for(const h of RAW){
    const k = h.code;
    if(!m.has(k)) m.set(k,{code:h.code,name:h.name,qty:0,cost:0,interest:0,debt:0,mv:0,profit:0,accts:new Set(),price:h.price,free_qty:0,no_div_qty:0,by_age_qty:0,by_both_qty:0,taxable_qty:0});
    const r = m.get(k);
    r.qty += h.qty;
    r.cost += h.qty*h.cost_price;
    r.interest += (h.interest||0);
    r.free_qty += (h.free_qty||0);
    r.no_div_qty += (h.no_div_qty||0);
    r.by_age_qty += (h.by_age_qty||0);
    r.by_both_qty += (h.by_both_qty||0);
    r.taxable_qty += (h.taxable_qty||0);
    r.debt += (h.debt||0);
    r.mv += h.market_value;
    r.profit += h.hold_profit;
    r.accts.add(h.account);
    r.price = h.price;
  }
  return [...m.values()].map(r=>({
    code:r.code, name:r.name, qty:r.qty,
    cost_price: r.qty? r.cost/r.qty : 0,
    cost_with_int: r.qty? (r.cost+r.interest)/r.qty : 0,
    interest:r.interest, debt:r.debt, free_qty:r.free_qty, no_div_qty:r.no_div_qty, by_age_qty:r.by_age_qty, by_both_qty:r.by_both_qty, taxable_qty:r.taxable_qty,
    total_cost:r.cost, price:r.price, market_value:r.mv,
    hold_profit:r.profit, hold_rate: r.cost? r.profit/r.cost : 0,
    accts:[...r.accts]
  }));
}

function costFiltered(rows){
  const q = QUERY.trim().toLowerCase();
  let out = q ? rows.filter(r=>r.code.toLowerCase().includes(q)||r.name.toLowerCase().includes(q)) : rows.slice();
  const k = SORT.key, d = SORT.dir;
  out.sort((a,b)=>{
    const av=a[k],bv=b[k];
    if(typeof av==='string') return av.localeCompare(bv)*d;
    return (av-bv)*d;
  });
  return out;
}

function costSummary(rows, acctName){
  const mv=rows.reduce((s,r)=>s+(r.market_value||0),0);
  const cost=rows.reduce((s,r)=>s+(r.total_cost!==undefined?r.total_cost:r.qty*r.cost_price),0);
  const profit=rows.reduce((s,r)=>s+(r.hold_profit||0),0);
  const interest=rows.reduce((s,r)=>s+(r.interest||0),0);
  const debt=acctLiability(acctName);
  return {mv,cost,profit,interest,debt,rate:cost?profit/cost:0,
    codes:new Set(rows.map(r=>r.code)).size, accts: ACCTS.length || new Set(RAW.map(h=>h.account)).size};
  // accts 用 RAW 全量账户，避免合并行去重后把账户数算少
}

const COST_COLS = [
  {key:'code',label:'代码',l:true},
  {key:'name',label:'名称',l:true},
  {key:'accts',label:'账户',l:true},
  {key:'qty',label:'数量'},
  {key:'cost_price',label:'账本成本价'},
  {key:'cost_with_int',label:'含息成本价'},
  {key:'free_qty',label:'卖出无税'},
  {key:'price',label:'实时股价'},
  {key:'total_cost',label:'成本额'},
  {key:'market_value',label:'市值'},
  {key:'hold_profit',label:'持仓盈亏'},
  {key:'hold_rate',label:'盈亏率'}
];

function renderCostCards(rows, acctName){
  const s = costSummary(rows, acctName);
  $('costCards').innerHTML = `
    <div class="card"><div class="k">总市值</div><div class="v">¥${fmt(s.mv)}</div></div>
    <div class="card"><div class="k">账本总成本</div><div class="v">¥${fmt(s.cost)}</div></div>
    <div class="card"><div class="k">融资负债（TZZB）</div><div class="v">¥${fmt(s.debt)}</div></div>
    <div class="card"><div class="k">总持仓盈亏</div><div class="v ${cls(s.profit)}">${s.profit>0?'+':''}¥${fmt(s.profit)}</div></div>
    <div class="card"><div class="k">总盈亏率</div><div class="v ${cls(s.rate)}">${pct(s.rate)}</div></div>
    <div class="card"><div class="k">持仓标的</div><div class="v">${s.codes} 只</div></div>
    <div class="card"><div class="k">账户数</div><div class="v">${s.accts} 个</div></div>`;
}

function costCell(r,col){
  const v = r[col.key];
  if(col.key==='code') return `<td class="l code">${esc(v)}</td>`;
  if(col.key==='name') return `<td class="l name">${esc(v)}</td>`;
  if(col.key==='accts'){
    // 明细行无 accts 字段，回退到 account（并做分组名映射）
    let a = Array.isArray(v) ? v : (r.account ? [r.account] : []);
    a = [...new Set(a.map(ACCT_GROUP))];
    return `<td class="l">${a.map(x=>`<span class="acct-tag">${esc(x)}</span>`).join('')||'—'}</td>`;
  }
  if(col.key==='qty') return `<td>${fmtQty(v)}</td>`;
  if(col.key==='free_qty'){
    const t = v===undefined?null:v;
    if(t===null) return '<td class="sub">—</td>';
    const q = r.qty||0;
    const pctv = q? t/q : 0;
    const bg = pctv>=0.999 ? 'taxfree' : (pctv>0 ? 'taxhalf' : 'taxnodiv');
    // 成因提示：未分红（无税） / 已满1年（免税）
    const nd=r.no_div_qty||0, ag=r.by_age_qty||0, bo=r.by_both_qty||0;
    let tip='';
    if(t===0) tip='有分红且未满1年，卖出需补红利税';
    else{
      const parts=[];
      if(nd) parts.push(`${fmtQty(nd)} 股该标的未分红`);
      if(ag) parts.push(`${fmtQty(ag)} 股已满1年`);
      if(bo) parts.push(`${fmtQty(bo)} 股既满1年又未分红`);
      tip='卖出无税：'+parts.join('，');
    }
    return `<td title="${esc(tip)}"><span class="${bg}">${fmtQty(t)}</span> <span class="sub fs11">${(pctv*100).toFixed(0)}%</span></td>`;
  }
  if(col.key==='hold_profit') return `<td class="${cls(v)}">${v>0?'+':''}${fmt(v)}</td>`;
  if(col.key==='hold_rate') return `<td class="${cls(v)}">${pct(v)}</td>`;
  return `<td>${fmt(v)}</td>`;
}

function costTableHTML(rows,title,badge){
  const data = costFiltered(rows);
  const s = costSummary(data, null);
  const head = COST_COLS.map(c=>`<th class="${c.l?'l':''} sortable" data-key="${c.key}">${c.label}${SORT.key===c.key?`<span class="arrow">${SORT.dir<0?'▼':'▲'}</span>`:''}</th>`).join('');
  let body = '';
  if(!data.length) body = `<tr><td colspan="${COST_COLS.length}" class="l sub pad24-14">无匹配记录</td></tr>`;
  else for(const r of data){
    const c = Object.assign({},r);
    if(c.total_cost===undefined) c.total_cost = c.qty*c.cost_price;
    body += `<tr class="rowlink" data-code="${esc(c.code)}" data-name="${esc(c.name)}">`+COST_COLS.map(col=>costCell(c,col)).join('')+'</tr>';
  }
  const foot = `<tr>
    <td class="l">合计</td><td class="l">${data.length} 条</td><td></td>
    <td>${fmtQty(data.reduce((x,r)=>x+r.qty,0))}</td><td></td>
    <td>${fmtQty(data.reduce((x,r)=>x+(r.free_qty||0),0))}</td>
    <td></td><td></td>
    <td>${fmt(s.cost)}</td><td>${fmt(s.mv)}</td>
    <td class="${cls(s.profit)}">${s.profit>0?'+':''}${fmt(s.profit)}</td>
    <td class="${cls(s.rate)}">${pct(s.rate)}</td></tr>`;
  return `<div class="panel"><h2>${esc(title)} ${badge||''}</h2>
    <div class="scrollx"><table><thead><tr>${head}</tr></thead>
    <tbody>${body}</tbody><tfoot>${foot}</tfoot></table></div></div>`;
}

// 行情时间：腾讯返回 "20261214135306" 或 "2026/12/14 13:37:00"
function fmtRTTime(t){
  if(!t) return '';
  if(/^\d{14}$/.test(t)){
    return t.slice(0,4)+'-'+t.slice(4,6)+'-'+t.slice(6,8)+' '+t.slice(8,10)+':'+t.slice(10,12)+':'+t.slice(12,14);
  }
  return t;
}
function buildStamp(d){
  const snap = d.snapshot_at || '—';
  let txt = '持仓快照 ' + snap;
  if(d.rt_hit){
    txt += ' · 实时行情 ' + fmtRTTime(d.rt_at) + '（' + d.rt_hit + ' 只）';
  }else{
    txt += ' · 实时行情不可用，显示快照价';
  }
  txt += ' · 共 ' + RAW.length + ' 条';
  return txt;
}

function renderCostAcctTabs(){
  const box = $('costAcctTabs');
  if(VIEW!=='account'){ box.style.display='none'; return; }
  box.style.display='flex';
  box.innerHTML = `<div class="tab ${ACCT===''?'active':''}" data-acct="">全部账户</div>` +
    accounts().map(x=>`<div class="tab ${ACCT===x?'active':''}" data-acct="${esc(x)}">${esc(x)}</div>`).join('');
  box.querySelectorAll('.tab').forEach(t=>t.onclick=()=>{ ACCT=t.dataset.acct; renderCost(); renderCostAcctTabs(); });
}

function renderCost(){
  const viewRows = VIEW==='merged' ? mergedRows() : (ACCT ? rowsOfGroup(ACCT) : RAW);
  // 负债传分组名：东北系需汇总东北+东北融两账户
  renderCostCards(viewRows, ACCT||null);
  const box = $('costTables');
  if(VIEW==='merged'){
    const mr = mergedRows();
    box.innerHTML = costTableHTML(mr,'合并账户 · 按股票汇总',`<span class="badge">${mr.length} 只标的</span>`);
  }else{
    const grpInfo = g => {
      const rs = rowsOfGroup(g);
      const types = [...new Set(rs.map(h=>h.account_type).filter(Boolean))];
      // 信用优先展示（东北系含信用账户）
      const type = types.includes('信用') ? '信用' : (types[0]||'');
      return {n:rs.length, type};
    };
    if(ACCT){
      const info = grpInfo(ACCT);
      const at = info.type==='信用'?'credit':'normal';
      box.innerHTML = costTableHTML(rowsOfGroup(ACCT), ACCT+' · 持仓明细',
        `<span class="badge ${at}">${esc(info.type)}</span><span class="badge">${info.n} 只</span>`);
    }else{
      box.innerHTML = accounts().map(a=>{
        const info = grpInfo(a);
        const at = info.type==='信用'?'credit':'normal';
        return costTableHTML(rowsOfGroup(a), a+' · 持仓明细',
          `<span class="badge ${at}">${esc(info.type)}</span><span class="badge">${info.n} 只</span>`);
      }).join('');
    }
  }
  box.querySelectorAll('th.sortable').forEach(th=>th.onclick=()=>{
    const k=th.dataset.key;
    if(SORT.key===k) SORT.dir*=-1; else SORT={key:k,dir:(k==='code'||k==='name'||k==='accts')?1:-1};
    renderCost();
  });
  // 点击任意持仓行 → 下钻该股详情
  box.querySelectorAll('tr.rowlink').forEach(tr=>{
    tr.onclick = ()=> openStock(tr.dataset.code, tr.dataset.name);
  });
}

async function loadCost(){
  if(!getToken()){ needToken(); return; }
  DONE.cost = false;
  $('costLoading').style.display='block'; $('costContent').style.display='none'; $('costLoading').textContent='正在加载持仓数据…';
  clearErr();
  try{
    const [d, tx] = await Promise.all([fetchJSON(API_COST), loadTaxAll()]);
    RAW = d.holdings || [];
    ACCTS = d.accounts || [];
    // 把免税股数按 (账户组, 代码) 分摊回各持仓行
    if(tx && tx.stocks){
      const byKey = new Map();
      for(const t of tx.stocks) byKey.set(t.account+'|'+t.code, t);
      for(const h of RAW){
        const g = ACCT_GROUP(h.account);
        const t = byKey.get(g+'|'+h.code);
        // 成本表「卖出无税」＝无需补税的股数（未分红 + 已满1年）
        h.free_qty   = t ? (t.cleared_qty||0) : 0;
        h.no_div_qty = t ? (t.cleared_by_nodiv||0) : 0;  // 仅未分红
        h.by_age_qty = t ? (t.cleared_by_age||0) : 0;    // 仅满1年
        h.by_both_qty= t ? (t.cleared_by_both||0) : 0;   // 两者兼有
        h.taxable_qty= t ? (t.taxable_qty||0) : 0;
      }
    }
    COST_STAMP = buildStamp(d);
    DONE.cost = true;
    if(!RAW.length){ $('costLoading').innerHTML='<div class="empty">暂无持仓数据</div>'; return; }
    $('costLoading').style.display='none'; $('costContent').style.display='block';
    $('stamp').textContent = COST_STAMP;
    renderCostAcctTabs(); renderCost();
  }catch(e){
    $('costLoading').style.display='none';
    if(!handleAuth(e)) showErr('持仓加载失败：'+e.message+'（如为证书提示，请先在浏览器信任 CA 证书）');
  }
}

// ================= 视图二：单只股票详情 =================
let CURSTOCK = null;          // {code,name}
let DTRADES = [];             // 该股全量流水（服务端已按 code 过滤）
let DSTAMP = '';
let DHOLD_ACCT = '';   // 分账户持仓表当前选中（联动流水筛选）

function opTag(op){
  let c='op-other';
  if(op==='买入') c='op-buy'; else if(op==='卖出') c='op-sell'; else if(op==='派息') c='op-div';
  return `<span class="op-tag ${c}">${esc(op)}</span>`;
}
function acctBadge(type){
  return `<span class="badge ${type==='信用'?'credit':'normal'}">${esc(type||'')}</span>`;
}

// 该股持仓：按账户逐行（东北与东北融合并为「东北系」），详情页恒定口径
function stockHoldings(code){
  const m = new Map();
  for(const h of RAW){
    if(h.code!==code) continue;
    const g = ACCT_GROUP(h.account);
    if(!m.has(g)) m.set(g,{account:g,account_type:'',account_id:h.account_id,
      qty:0,cost:0,interest:0,mv:0,profit:0,price:h.price});
    const r = m.get(g);
    r.qty += h.qty||0;
    r.cost += (h.qty||0)*(h.cost_price||0);
    r.interest += h.interest||0;
    r.mv += h.market_value||0;
    r.profit += h.hold_profit||0;
    r.price = h.price;
    if(h.account_type==='信用') r.account_type='信用';
    else if(!r.account_type) r.account_type=h.account_type||'';
  }
  return [...m.values()].map(r=>({
    account:r.account, account_id:r.account_id, account_type:r.account_type,
    qty:r.qty,
    cost_price: r.qty? r.cost/r.qty : 0,
    cost_with_int: r.qty? (r.cost+r.interest)/r.qty : 0,
    total_cost: r.cost,
    price:r.price, market_value:r.mv,
    hold_profit:r.profit, hold_rate: r.cost? r.profit/r.cost : 0,
    interest:r.interest
  }));
}


function stockSummary(rows){
  const mv=rows.reduce((s,r)=>s+(r.market_value||0),0);
  const cost=rows.reduce((s,r)=>s+(r.total_cost!==undefined?r.total_cost:r.qty*r.cost_price),0);
  const interest=rows.reduce((s,r)=>s+(r.interest||0),0);
  const profit=rows.reduce((s,r)=>s+(r.hold_profit||0),0);
  const qty=rows.reduce((s,r)=>s+(r.qty||0),0);
  return {mv,cost,interest,profit,qty,
    cost_price: qty?cost/qty:0,
    cost_with_int: qty?(cost+interest)/qty:0,
    price: rows.length?rows[0].price:0,
    rtPct: (rows.length&&rows[0].rt_change_pct!=null&&rows[0].realtime)
      ? ((rows[0].rt_change_pct>0?'+':'')+rows[0].rt_change_pct.toFixed(2)+'%') : '',
    rate: cost?profit/cost:0};
}

function renderDCards(rows){
  const s = stockSummary(rows);
  $('dCards').innerHTML = `
    <div class="card"><div class="k">持仓数量</div><div class="v">${fmtQty(s.qty)}</div></div>
    <div class="card"><div class="k">账本成本价</div><div class="v">${fmt(s.cost_price)}</div></div>
    <div class="card"><div class="k">含息成本价</div><div class="v">${fmt(s.cost_with_int)}</div></div>
    <div class="card"><div class="k">实时股价</div><div class="v">${fmt(s.price)}<span class="sub fs11 ml4">${s.rtPct}</span></div></div>
    <div class="card"><div class="k">成本额</div><div class="v">¥${fmt(s.cost)}</div></div>
    <div class="card"><div class="k">市值</div><div class="v">¥${fmt(s.mv)}</div></div>
    <div class="card"><div class="k">持仓盈亏</div><div class="v ${cls(s.profit)}">${s.profit>0?'+':''}¥${fmt(s.profit)}</div></div>
    <div class="card"><div class="k">盈亏率</div><div class="v ${cls(s.rate)}">${pct(s.rate)}</div></div>`;
}

function renderDHold(rows){
  const head = `<thead><tr>
    <th class="l">账户</th><th class="l">类型</th><th>数量</th>
    <th>账本成本价</th><th>含息成本价</th><th>实时股价</th>
    <th>成本额</th><th>市值</th><th>持仓盈亏</th><th>盈亏率</th>
  </tr></thead>`;
  let body='';
  if(!rows.length){
    body=`<tr><td colspan="10" class="l sub pad22-14">该标的已清仓或不在当前筛选账户内</td></tr>`;
  }else{
    for(const r of rows){
      const accts = [r.account];
      const at = r.account_type || '';
      const tc = r.total_cost!==undefined?r.total_cost:r.qty*r.cost_price;
      const act = (typeof DHOLD_ACCT!=='undefined' && DHOLD_ACCT && DHOLD_ACCT===r.account) ? ' on' : '';
      body += `<tr class="dhold${act}" data-acct="${esc(r.account||'')}">
        <td class="l">${accts.map(x=>`<span class="acct-tag">${esc(x)}</span>`).join('')||'—'}
          <span class="pick">点击筛选</span></td>
        <td class="l">${acctBadge(at)}</td>
        <td>${fmtQty(r.qty)}</td>
        <td>${fmt(r.cost_price)}</td>
        <td>${fmt(r.cost_with_int)}</td>
        <td>${fmt(r.price)}</td>
        <td>${fmt(tc)}</td>
        <td>${fmt(r.market_value)}</td>
        <td class="${cls(r.hold_profit)}">${r.hold_profit>0?'+':''}${fmt(r.hold_profit)}</td>
        <td class="${cls(r.hold_rate)}">${pct(r.hold_rate)}</td></tr>`;
    }
  }
  const s=stockSummary(rows);
  const foot=`<tfoot><tr>
    <td class="l">合计</td><td class="l">${rows.length} 项</td>
    <td>${fmtQty(s.qty)}</td><td>${fmt(s.cost_price)}</td><td>${fmt(s.cost_with_int)}</td>
    <td>${fmt(s.price)}</td><td>${fmt(s.cost)}</td><td>${fmt(s.mv)}</td>
    <td class="${cls(s.profit)}">${s.profit>0?'+':''}${fmt(s.profit)}</td>
    <td class="${cls(s.rate)}">${pct(s.rate)}</td></tr></tfoot>`;
  $('dHoldTable').innerHTML = head+'<tbody>'+body+'</tbody>'+foot;

  // 点某账户行 → 流水按该账户自动筛选
  $('dHoldTable').querySelectorAll('tr.dhold').forEach(tr=>{
    tr.onclick = ()=>{
      const a = tr.dataset.acct || '';
      const sel = $('dAcct');
      // 再次点击同一账户 = 取消筛选
      if(DHOLD_ACCT === a && a !== ''){
        DHOLD_ACCT = '';
        sel.value = '';
      }else{
        DHOLD_ACCT = a;
        // 确保下拉里有这个账户选项（正常已由 initDetailOptions 生成）
        if(a && ![...sel.options].some(o=>o.value===a)){
          sel.insertAdjacentHTML('beforeend', `<option value="${esc(a)}">${esc(a)}</option>`);
        }
        sel.value = a;
      }
      renderDTrades();
      renderDHold(rows);   // 刷新高亮
      // 流水区滚入视野，避免用户手动找
      const tgt = document.querySelector('#dTrades');
      if(tgt) tgt.closest('.panel').scrollIntoView({behavior:'smooth', block:'nearest'});
    };
  });
}

function dFiltered(){
  const a=$('dAcct').value, o=$('dOp').value, st=$('dStart').value, en=$('dEnd').value;
  return DTRADES.filter(t=>{
    if(a && t.account_name!==a) return false;
    if(o && t.op!==o) return false;
    if(st && t.trade_date<st) return false;
    if(en && t.trade_date>en) return false;
    return true;
  });
}

function dSummary(rows){
  let buy=0,sell=0,div=0,fee=0,buyQ=0,sellQ=0;
  for(const t of rows){
    if(t.op==='买入'){ buy+=t.money||0; buyQ+=t.qty||0; }
    else if(t.op==='卖出'){ sell+=t.money||0; sellQ+=t.qty||0; }
    else if(t.op==='派息') div+=t.money||0;
    fee += t.fee_total||0;
  }
  return {buy,sell,div,fee,buyQ,sellQ,n:rows.length};
}

function renderDTrades(){
  const rows = dFiltered();
  const head = `<thead><tr>
    <th class="l">日期</th><th class="l">账户</th><th>类型</th><th>数量</th>
    <th>成交价</th><th>每股均价</th><th>成交金额</th><th>费用</th>
    <th class="l">持股批次 / 免税窗口</th><th class="l">备注</th>
  </tr></thead>`;
  let body='';
  if(!rows.length){
    body=`<tr><td colspan="10" class="l sub pad22-14">无匹配流水</td></tr>`;
  }else{
    for(const t of rows){
      const isDiv=(t.op==='派息'||t.op==='缴税');
      const avg = t.qty ? (t.money||0)/t.qty : null;
      const st = TAX && TAX.stocks ? TAX.stocks.find(x=>x.code===t.code) : null;
      const hint = lotHintFor(t, st) || sellHint(t, st);
      body += `<tr>
        <td class="l">${esc(t.trade_date)}</td>
        <td class="l"><span class="acct-tag">${esc(t.account_name)}</span></td>
        <td>${opTag(t.op)}</td>
        <td>${isDiv?'—':fmtQty(t.qty)}</td>
        <td>${isDiv?'—':fmt(t.price)}</td>
        <td>${(avg==null||isDiv)?'—':fmt(avg)}</td>
        <td>${fmt(t.money)}</td>
        <td class="sub">${(t.fee_total>0)?fmt(t.fee_total):''}</td>
        <td class="l">${hint||'<span class="sub fs12">—</span>'}</td>
        <td class="l sub fs12">${esc(t.remark||'')}</td></tr>`;
    }
  }
  // 若由分账户持仓点击而来，在表头下方插一条筛选提示
  const banner = DHOLD_ACCT
    ? `<div class="acct-banner">
         已按账户「<b>${esc(DHOLD_ACCT)}</b>」筛选 · 共 ${rows.length} 笔
         <a href="#" id="dClearAcct" class="link">清除</a>
       </div>` : '';
  const s=dSummary(rows);
  const foot=`<tfoot><tr>
    <td class="l">合计</td><td class="l">${s.n} 笔</td><td></td>
    <td>买 ${fmtQty(s.buyQ)} / 卖 ${fmtQty(s.sellQ)}</td><td></td><td></td>
    <td>买 ${fmt(s.buy)} / 卖 ${fmt(s.sell)}</td>
    <td>${fmt(s.fee)}</td><td class="l"></td><td class="l"></td></tr></tfoot>`;
  const wrap = $('dTrades').closest('.panel');
  let old = wrap.querySelector('#dAcctBanner');
  if(old) old.remove();
  if(banner){
    const div = document.createElement('div');
    div.id = 'dAcctBanner';
    div.innerHTML = banner;
    wrap.insertBefore(div, wrap.firstChild);
    const clr = div.querySelector('#dClearAcct');
    if(clr) clr.onclick = e=>{ e.preventDefault(); DHOLD_ACCT=''; $('dAcct').value=''; renderDTrades(); if(CURSTOCK) renderDHold(stockHoldings(CURSTOCK.code)); };
  }
  $('dTrades').innerHTML = head+'<tbody>'+body+'</tbody>'+foot;
}

// ================= 卖出盈亏计算器 =================
// 口径：
//   卖出金额   = 卖出价 × 数量
//   卖出费用   = 佣金（万0.641，最低5元）+ 印花税（0.05%，仅卖出）+ 过户费（0.001%）
//   净回款     = 卖出金额 − 卖出费用
//   含息成本   = ∑(每批买入金额+费) + 该股累计利息
//   红利税     = ∑ 各批次(卖出股数 × 每股累计股息 × 税率)  —— 仅"有分红且未满1年"的批次
//   盈利       = 净回款 − 含息成本 − 红利税
const SELL_FEE = {
  commissionRate: 0.0000641, // 佣金费率（实测万0.641）
  commissionMin: 5,          // 佣金最低 5 元
  stampRate: 0.0005,         // 印花税 0.05%（仅卖出方）
  transferRate: 0.00001,     // 过户费 0.001%
};

let CALC_QTY = 0;   // 用户调整后的卖出数量（0 表示用默认=100 股，不足 100 时取持仓数）
const CALC_QTY_DEFAULT = 100; // 卖出数量默认值（用户 2026-12-15 指定）
let CALC_PRICE = 0; // 用户调整后的卖出价（0 表示用默认）

// 取「当前价」在页面上实际显示的小数位数（与 .card 里的实时股价同一口径）
function currentPriceDecimals(p){
  const s = fmt(p);
  const i = s.indexOf('.');
  return i<0 ? 0 : (s.length - i - 1);
}

// 默认卖出价：不小于含息成本价的最小合法价位（小数位数与当前价一致）
function defaultSellPrice(costWithInt, dec){
  if(!(costWithInt>0)) return 0;
  const d = dec===undefined ? 2 : dec;
  const step = Math.pow(10, -d);
  // 先按步长向上取整到「最小价位」，再消除浮点误差
  const ticks = Math.ceil(costWithInt/step - 1e-9);
  return +(ticks*step).toFixed(d);
}

function calcSellFees(amount){
  const comm = Math.max(amount*SELL_FEE.commissionRate, SELL_FEE.commissionMin);
  const stamp = amount*SELL_FEE.stampRate;
  const transfer = amount*SELL_FEE.transferRate;
  return {comm, stamp, transfer, total: comm+stamp+transfer};
}

// 计算指定数量下应缴红利税（FIFO：按买入先后消耗批次）
function calcDividendTax(lots, sellQty){
  if(!lots || !lots.length) return {tax:0, detail:[]};
  let need = sellQty, tax = 0;
  const detail = [];
  for(const l of lots){
    if(need<=0) break;
    if(!(l.qty>0)) continue;
    const take = Math.min(need, l.qty);
    need -= take;
    if(l.has_div && !l.is_free && l.div_per_share>0 && l.tax_rate>0){
      const t = take * l.div_per_share * (l.tax_rate/100);
      tax += t;
      detail.push({buy_date:l.buy_date, qty:take, dps:l.div_per_share, rate:l.tax_rate, tax:t});
    }
  }
  return {tax, detail};
}

// 免红利税的最大可卖数量：按 FIFO 顺序，只有「已满 1 年」的批次卖出不补税。
// 从最早的批次开始累加，直到遇到第一个仍需补税的批次为止。
function freeTaxQty(lots){
  if(!lots || !lots.length) return 0;
  let q = 0;
  for(const l of lots){
    if(!(l.qty>0)) continue;
    // 该批次卖出是否产生红利税
    const taxed = l.has_div && !l.is_free && l.div_per_share>0 && l.tax_rate>0;
    if(taxed) break; // FIFO：遇到要交税的批次，后面的都排它之后，同样要交
    q += l.qty;
  }
  return q;
}

// 计算某组价格/数量下的盈亏（供求解最小盈利价复用，逻辑与 calcResultHTML 一致）
function calcProfitAt(price, qty){
  const {totalQty, costWithIntTotal} = CALC_CTX;
  const amount = price*qty;
  const fee = calcSellFees(amount);
  const netProceeds = amount - fee.total;
  const sellCost = costWithIntTotal * (qty/totalQty);
  const taxReady = !!(TAX && TAX.stocks && TAX.stocks.some(x=>x.code===CURSTOCK.code));
  const dt = taxReady ? calcDividendTax(currentLots(), qty) : {tax:0};
  return netProceeds - sellCost - dt.tax;
}

// 求「预计盈利为正」的最小合法价位：从默认价起按最小价位向上试，
// 盈利对价格单调递增，故首次转正即为答案；上限 10000 个价位防止死循环。
function minProfitPrice(qty){
  if(!CALC_CTX || !(qty>0)) return 0;
  const unit = Math.pow(10, -CALC_CTX.dec);
  let ticks = Math.max(1, Math.round(CALC_CTX.defPrice/unit));
  for(let i=0; i<10000; i++){
    const p = +(ticks*unit).toFixed(CALC_CTX.dec);
    if(calcProfitAt(p, qty) > 0) return p;
    ticks++;
  }
  return 0;
}

function currentLots(){
  if(!TAX || !TAX.stocks || !CURSTOCK) return [];
  // 合并所有账户组的批次（按买入日升序，保证 FIFO）
  // 严格只取与当前标的一致的数据，防止拿到其它票的残留批次
  const all = [];
  for(const st of TAX.stocks){
    if(st.code!==CURSTOCK.code) continue;
    for(const l of (st.lots||[])){
      if(l && l.qty>0) all.push(l);
    }
  }
  all.sort((a,b)=> (a.buy_date<b.buy_date?-1:(a.buy_date>b.buy_date?1:0)));
  return all;
}

// 计算器上下文（renderCalc 时写入，供结果区局部刷新复用）
let CALC_CTX = null; // {defPrice, totalQty, costWithIntTotal, dec}

// 从当前持仓推导计算器上下文；持仓为 0 时返回 {totalQty:0}，无数据返回 null
function calcContext(){
  if(!CURSTOCK || !RAW || !RAW.length) return null;
  const rows = stockHoldings(CURSTOCK.code);
  const s = stockSummary(rows);
  const totalQty = Math.round(s.qty||0);
  if(totalQty<=0) return {totalQty:0};
  // 报价小数位与页面「实时股价」显示完全一致；无实时价时退回账本成本价推断
  const dec = currentPriceDecimals(s.price || s.cost_price || 0);
  return {
    defPrice: defaultSellPrice(s.cost_with_int, dec),
    dec,
    totalQty,
    costWithIntTotal: (s.cost||0) + (s.interest||0), // 含息成本总额
  };
}

// 解析当前生效的卖出价/数量
function calcCurrent(){
  if(!CALC_CTX) return null;
  const price = CALC_PRICE>0 ? CALC_PRICE : CALC_CTX.defPrice;
  const qty = CALC_QTY>0
    ? Math.min(CALC_QTY, CALC_CTX.totalQty)
    : Math.min(CALC_QTY_DEFAULT, CALC_CTX.totalQty);
  return {price, qty};
}

// 只渲染结果区（输入过程中调用，避免整块重绘导致输入框失焦）
function renderCalcResult(){
  const box = $('dCalcBox');
  if(!box || !CALC_CTX) return;
  const el = box.querySelector('.calc-result');
  if(!el) return;
  const cur = calcCurrent();
  if(!cur) return;
  el.innerHTML = calcResultHTML(cur.price, cur.qty);
}

function calcResultHTML(price, qty){
  const {totalQty, costWithIntTotal} = CALC_CTX;
  const amount = price*qty;
  const fee = calcSellFees(amount);
  const netProceeds = amount - fee.total;

  // 按实际卖出比例分摊含息成本
  const sellCost = costWithIntTotal * (qty/totalQty);
  // 税数据是否已就绪：TAX 必须存在且包含当前标的，否则红利税不可信
  const taxReady = !!(TAX && TAX.stocks && TAX.stocks.some(x=>x.code===CURSTOCK.code));
  const dt = taxReady ? calcDividendTax(currentLots(), qty) : {tax:0, detail:[]};
  const profit = netProceeds - sellCost - dt.tax;
  const profitRate = sellCost>0 ? profit/sellCost : 0;

  const taxRows = dt.detail.length
    ? dt.detail.map(x=>`<tr><td class="l">${esc(x.buy_date)}</td><td>${fmtQty(x.qty)}</td>
        <td>${fmt(x.dps)}</td><td>${x.rate}%</td><td class="down">${fmt(x.tax)}</td></tr>`).join('')
    : '';

  return `
    <div class="cr-row"><span>卖出金额</span><b>¥${fmt(amount)}</b></div>
    <div class="cr-row fee"><span>卖出费用</span><b class="down">−¥${fmt(fee.total)}</b></div>
    <div class="fee-detail">
      佣金 ¥${fmt(fee.comm)} · 印花税 ¥${fmt(fee.stamp)} · 过户费 ¥${fmt(fee.transfer)}
    </div>
    <div class="cr-row"><span>净回款</span><b>¥${fmt(netProceeds)}</b></div>
    <div class="cr-row"><span>含息成本（按卖出比例）</span><b>−¥${fmt(sellCost)}</b></div>
    <div class="cr-row ${dt.tax>0?'fee':''}"><span>红利税</span><b class="${dt.tax>0?'down':''}">${!taxReady?'<span class="sub fs12">税数据加载中…</span>':(dt.tax>0?'−¥'+fmt(dt.tax):'¥0.00')}</b></div>
    ${taxRows?`<div class="scrollx tax-mini"><table><thead><tr><th class="l">买入批次</th><th>股数</th><th>每股股息</th><th>税率</th><th>税额</th></tr></thead><tbody>${taxRows}</tbody></table></div>`:''}
    <div class="cr-row total"><span>预计盈利</span><b class="${cls(profit)}">${profit>0?'+':''}¥${fmt(profit)}</b></div>
    <div class="cr-row"><span>盈利率（对含息成本）</span><b class="${cls(profitRate)}">${pct(profitRate)}</b></div>`;
}

function renderCalc(){
  const box = $('dCalcBox');
  if(!box) return;
  // 防御：RAW 尚未就绪或不属于当前标的时不渲染，避免用到上一只票的数据
  const ctx = calcContext();
  if(!ctx){ CALC_CTX=null; box.innerHTML=''; return; }
  if(ctx.totalQty<=0){
    CALC_CTX = null;
    box.innerHTML = '<div class="panel"><div class="panel-green-note">该标的已清仓，无持仓可计算。</div></div>';
    return;
  }
  CALC_CTX = ctx;
  const totalQty = ctx.totalQty;
  const dec = ctx.dec;
  const {price, qty} = calcCurrent();
  const pv = price.toFixed(dec);

  const stepBtn = (id,d)=>`<button class="step" data-step="${id}" data-d="${d}">${d>0?'+':'−'}</button>`;

  box.innerHTML = `
  <div class="panel calc-panel">
    <h2>卖出盈亏计算器 <span class="sub fs12 fw400">默认价＝不小于含息成本价的最小价位（${dec} 位小数）</span></h2>
    <div class="calc-body">
      <div class="calc-inputs">
        <div class="calc-group">
          <div class="calc-row">
            <label for="calcPriceInput">卖出价</label>
            <div class="stepper">${stepBtn('price',-1)}<input class="si" id="calcPriceInput" type="text" inputmode="decimal" autocomplete="off" value="${pv}">${stepBtn('price',1)}</div>
          </div>
          <div class="calc-quick">
            <button class="btn btn-sm" data-ptyp="minprofit" title="预计盈利为正的最小价位">最小盈利价</button>
            <button class="btn btn-sm" data-ptyp="reset" title="恢复为默认卖出价">默认价</button>
          </div>
        </div>

        <div class="calc-group">
          <div class="calc-row">
            <label for="calcQtyInput">卖出数量</label>
            <div class="stepper">${stepBtn('qty',-100)}<input class="si" id="calcQtyInput" type="text" inputmode="numeric" autocomplete="off" value="${qty}">${stepBtn('qty',100)}</div>
            <span class="sub fs12">共 ${fmtQty(totalQty)} 股</span>
          </div>
          <div class="calc-quick">
            <button class="btn btn-sm" data-qtyp="hundred">100股</button>
            <button class="btn btn-sm" data-qtyp="all">全部</button>
            <button class="btn btn-sm" data-qtyp="half">一半</button>
            <button class="btn btn-sm" data-qtyp="freetax" title="按 FIFO 顺序只卖已满 1 年、不产生红利税的批次">免红利税</button>
          </div>
        </div>

        <div class="sub fs12 calc-tip"></div>
        <div class="sub fs12">可直接输入价格与数量；价格两侧按钮按最小价位 ${Math.pow(10,-dec).toFixed(dec)} 元微调</div>
      </div>

      <div class="calc-result"></div>
    </div>
  </div>`;
  renderCalcResult();
  bindCalc();
}

function bindCalc(){
  const box = $('dCalcBox');
  if(!box || !CALC_CTX) return;
  const pin = $('calcPriceInput'), qin = $('calcQtyInput');

  const dec = CALC_CTX.dec;
  // 输入框数值写回视图（仅更新另一侧，不重绘自身）
  const syncInputs = ()=>{
    const cur = calcCurrent();
    if(!cur) return;
    if(pin && document.activeElement!==pin) pin.value = cur.price.toFixed(dec);
    if(qin && document.activeElement!==qin) qin.value = String(cur.qty);
  };
  const commit = ()=>{ syncInputs(); renderCalcResult(); };

  // 价格输入：允许中途输入 "12." 这类中间态
  if(pin){
    pin.addEventListener('input', ()=>{
      const v = parseFloat(pin.value.replace(/[^\d.]/g,''));
      if(isFinite(v) && v>0){ CALC_PRICE = v; renderCalcResult(); }
    });
    pin.addEventListener('blur', ()=>{
      let v = parseFloat(pin.value.replace(/[^\d.]/g,''));
      if(!isFinite(v) || v<=0) v = CALC_CTX.defPrice;
      const step = Math.pow(10, -dec);
      v = +(Math.round(v/step)*step).toFixed(dec); // 对齐到 1 个价位
      CALC_PRICE = v;
      pin.value = v.toFixed(dec);
      renderCalcResult();
    });
    pin.addEventListener('keydown', e=>{ if(e.key==='Enter'){ pin.blur(); } });
  }

  // 数量输入：整数，1 ≤ qty ≤ 持仓
  if(qin){
    qin.addEventListener('input', ()=>{
      const v = parseInt(qin.value.replace(/[^\d]/g,''),10);
      if(isFinite(v) && v>0){ CALC_QTY = Math.min(v, CALC_CTX.totalQty); renderCalcResult(); }
    });
    qin.addEventListener('blur', ()=>{
      let v = parseInt(qin.value.replace(/[^\d]/g,''),10);
      if(!isFinite(v) || v<=0) v = Math.min(CALC_QTY_DEFAULT, CALC_CTX.totalQty);
      v = Math.max(1, Math.min(CALC_CTX.totalQty, Math.round(v)));
      CALC_QTY = v;
      qin.value = String(v);
      renderCalcResult();
    });
    qin.addEventListener('keydown', e=>{ if(e.key==='Enter'){ qin.blur(); } });
  }

  box.querySelectorAll('.step').forEach(b=>{
    b.onclick = ()=>{
      const d = Number(b.dataset.d);
      const cur = calcCurrent();
      if(b.dataset.step==='price'){
        // 按最小价位（2 位小数时为 0.01）微调：先折算成整数价位再加减，避免浮点漂移
        const unit = Math.pow(10, -dec);
        const ticks = Math.round(cur.price/unit) + d;
        CALC_PRICE = Math.max(unit, +(ticks*unit).toFixed(dec));
      }else{
        CALC_QTY = Math.max(1, Math.min(CALC_CTX.totalQty, cur.qty + d));
      }
      commit();
    };
  });

  // 最小盈利价：按当前数量求解，盈利对价格单调递增，二分/逐档推进结果一致
  box.querySelectorAll('[data-ptyp]').forEach(b=>{
    b.onclick = ()=>{
      if(b.dataset.ptyp==='reset'){
        CALC_PRICE = 0; // 0 表示回到默认价（不小于含息成本价的最小价位）
        commit();
        return;
      }
      if(b.dataset.ptyp!=='minprofit') return;
      const cur = calcCurrent();
      if(!cur) return;
      const p = minProfitPrice(cur.qty);
      if(p>0){ CALC_PRICE = p; commit(); }
    };
  });

  box.querySelectorAll('[data-qtyp]').forEach(b=>{
    b.onclick = ()=>{
      const t = b.dataset.qtyp;
      if(t==='hundred') CALC_QTY = Math.min(CALC_QTY_DEFAULT, CALC_CTX.totalQty);
      else if(t==='all') CALC_QTY = CALC_CTX.totalQty;
      else if(t==='half') CALC_QTY = Math.max(1, Math.floor(CALC_CTX.totalQty/2));
      else if(t==='freetax'){
        // 免税批次数量；若全仓都要交税则为 0，退化为不动并提示
        const fq = Math.min(freeTaxQty(currentLots()), CALC_CTX.totalQty);
        if(fq>0) CALC_QTY = fq;
        else {
          const tip = box.querySelector('.calc-tip');
          if(tip){
            tip.textContent = '当前无可免税批次：该标的持仓均未满 1 年，卖出都要补红利税';
            tip.classList.add('warn');
            setTimeout(()=>{ tip.textContent=''; tip.classList.remove('warn'); }, 3200);
          }
          return;
        }
      }
      commit();
    };
  });
}

function renderDetail(){
  if(!CURSTOCK) return;
  const rows = stockHoldings(CURSTOCK.code);
  $('dName').textContent = CURSTOCK.name || '—';
  $('dCode').textContent = CURSTOCK.code;

  // 标题区账户标签（按账户明细逐项）
  $('dAcctTags').innerHTML = rows.map(r=>
    `<span class="acct-tag">${esc(r.account)}</span>${r.account_type?acctBadge(r.account_type):''}`
  ).join(' ');

  renderDCards(rows);
  renderTaxBox(TAX);
  renderCalc();
  renderDHold(rows);
  renderDTrades();

  const s = dSummary(dFiltered());
  DSTAMP = `${DTRADES.length} 笔流水 · 买 ¥${fmt(s.buy)} / 卖 ¥${fmt(s.sell)}`;
  $('dStamp').textContent = DSTAMP;
}

function initDetailOptions(){
  const accts = [...new Set(DTRADES.map(t=>t.account_name))];
  $('dAcct').innerHTML = '<option value="">全部账户</option>' +
    accts.map(a=>`<option value="${esc(a)}">${esc(a)}</option>`).join('');
  const ops = [...new Set(DTRADES.map(t=>t.op))];
  const order=['买入','卖出','派息','缴税'];
  ops.sort((x,y)=>order.indexOf(x)-order.indexOf(y));
  $('dOp').innerHTML = '<option value="">全部类型</option>' +
    ops.map(o=>`<option value="${esc(o)}">${esc(o)}</option>`).join('');
}

// ===== 红利税免税批次 =====
// 每只股票：FIFO 批次（买入日→免税日）与免税窗口
let TAX = null;        // 当前股票税批次数据
let TAX_ALL = null;    // 全部标的（用于成本页汇总）

const fmtDate = d => d || '—';

function daysCn(n){
  if(n==null) return '';
  if(n<=0) return '已免税';
  if(n<30) return n+' 天';
  if(n<365) return Math.round(n/30)+' 个月';
  return (n/365).toFixed(1)+' 年';
}

// 批次状态标签
function lotTag(l){
  // 没经历过分红：卖出根本不产生红利税，与持股期限无关
  if(l.has_div===false) return `<span class="taxnodiv">无分红·无税</span>`;
  if(l.is_free) return `<span class="taxfree">已满1年</span>`;
  // 30 天内即将免税
  if(l.days_to_free!=null && l.days_to_free<=30)
    return `<span class="taxsoon">${l.days_to_free}天后免税</span>`;
  if(l.is_half) return `<span class="taxhalf">卖出补10%</span>`;
  return `<span class="taxfull">卖出补20%</span>`;
}

// loadTaxAll 全部标的税数据（成本页汇总用）。
// 加时间戳做 30 秒缓存，避免盘中持仓变化后一直用旧数据。
let TAX_ALL_AT = 0;
async function loadTaxAll(force){
  const fresh = TAX_ALL && (Date.now() - TAX_ALL_AT < 30000);
  if(fresh && !force) return TAX_ALL;
  try{
    TAX_ALL = await fetchJSON(API_TAX);
    TAX_ALL_AT = Date.now();
  }catch(e){
    if(!TAX_ALL) TAX_ALL = null;
  }
  return TAX_ALL;
}

async function loadTaxFor(code){
  try{ return await fetchJSON(API_TAX + '?code=' + encodeURIComponent(code)); }
  catch(e){ return null; }
}

// 渲染免税概览（详情页顶部面板）
function renderTaxBox(d){
  const box = $('dTaxBox');
  if(!d || !d.stocks || !d.stocks.length){ box.innerHTML=''; return; }
  const st = d.stocks.find(x=>x.code===CURSTOCK.code) || d.stocks[0];
  const pctFree = st.qty ? st.free_qty/st.qty : 0;
  const noDiv = st.no_div_qty||0, taxable = st.taxable_qty||0, cleared = st.cleared_qty||0;

  let html = `<div class="subttl">红利税 · 免税进度</div>
  <div class="panel">
    <h2>卖出无需补税 <span class="badge">${fmtQty(cleared)} / ${fmtQty(st.qty)} 股</span>
      <span class="badge">${st.qty?((cleared/st.qty*100).toFixed(1)):0}%</span>
      ${st.cleared_by_nodiv?`<span class="taxnodiv">未分红 ${fmtQty(st.cleared_by_nodiv)} 股</span>`:''}
      ${st.cleared_by_age?`<span class="taxfree">已满1年 ${fmtQty(st.cleared_by_age)} 股</span>`:''}
      ${st.cleared_by_both?`<span class="taxfree">满1年且未分红 ${fmtQty(st.cleared_by_both)} 股</span>`:''}
      ${taxable?`<span class="taxhalf">需补税 ${fmtQty(taxable)} 股</span>`:''}
    </h2>
    <div class="pad14-18">
      ${st.has_div_history
        ? `<div class="sub fs12 mb10">
             该标的共分红 <b>${st.div_count}</b> 次，最近一次 <b>${esc(st.last_div_day||'—')}</b>。
             只有<b>经历过分红</b>且<b>持股不满1年</b>的股份，卖出时才需补缴红利税。
           </div>`
        : `<div class="tax-ok-note">
             ✅ 该标的<b>从未分红</b>，卖出时不产生红利税，无需等待免税期。
           </div>`}
      <div class="bar bar-lg mb14"><i class="barfill" data-w="${st.qty?(cleared/st.qty*100).toFixed(1):0}"></i></div>`;

  // 批次明细
  html += `<div class="sub fs12 fw600 mb8">持仓批次（先买先卖）</div>
    <table class="mb4"><thead><tr>
      <th class="l">买入日</th><th>数量</th><th>已持有</th><th>经历分红</th>
      <th class="l">状态</th><th class="l">免税起</th><th>距免税</th></tr></thead><tbody>`;
  for(const l of st.lots){
    const soon = (!l.is_free && l.has_div && l.days_to_free!=null && l.days_to_free<=30);
    const c = !l.has_div ? 'lotnodiv' : (l.is_free?'lotfree':(soon?'lotfree':(l.is_half?'lothalf':'lotfull')));
    let freCol, freDays;
    if(l.has_div===false){ freCol='—'; freDays='<span class="muted">无税</span>'; }
    else if(l.is_free){ freCol='已生效'; freDays='已无税'; }
    else { freCol=esc(l.free_date); freDays=(l.days_to_free===0?'明天起免税':daysCn(l.days_to_free)); }
    html += `<tr>
      <td class="l">${esc(l.buy_date)}</td>
      <td>${fmtQty(l.qty)}</td>
      <td class="${c}">${daysCn(l.hold_days)}</td>
      <td>${l.has_div?`<span class="sub">${l.div_count} 次</span>`:'<span class="taxnodiv">0</span>'}</td>
      <td class="l">${lotTag(l)}</td>
      <td class="l">${freCol}</td>
      <td class="${c}">${freDays}</td></tr>`;
  }
  html += `</tbody></table></div></div>`;

  // 下一次免税窗口
  if(st.windows && st.windows.length){
    const n = st.windows[0];
    const rest = st.windows.slice(1, 5);
    html += `<div class="subttl">下一次免税窗口</div>
    <div class="panel">
      <div class="winline win-next">
        <span class="wdate">${esc(n.date)}</span>
        <span class="wdays ${n.days<=14?'soon':''}">${n.days<=0?'今日':(n.days+' 天后')}</span>
        <span class="wname"><b>+${fmtQty(n.qty)} 股</b> 起免税（该日起卖出不补税）</span>
        <span class="wqty">届时无税 ${fmtQty(cleared+n.qty)}/${fmtQty(st.qty)}</span>
        <span class="wbar"><span class="bar"><i class="barfill" data-w="${st.qty?((cleared+n.qty)/st.qty*100).toFixed(1):0}"></i></span></span>
      </div>`;
    for(const w of rest){
      html += `<div class="winline dim">
        <span class="wdate">${esc(w.date)}</span>
        <span class="wdays">${w.days} 天后</span>
        <span class="wname">+${fmtQty(w.qty)} 股</span>
        <span class="wqty">届时 ${fmtQty(cleared+w.qty_after-st.free_qty)}/${fmtQty(st.qty)}</span>
        <span class="wbar"><span class="bar"><i class="barfill green" data-w="${st.qty?((cleared+w.qty_after-st.free_qty)/st.qty*100).toFixed(1):0}"></i></span></span>
      </div>`;
    }
    html += `</div>`;
  }else if(cleared===st.qty){
    html += `<div class="subttl">下一次免税窗口</div>
    <div class="panel panel-green-note">
      ✅ 全部持仓卖出均无需补缴红利税${noDiv===st.qty?'（该标的未分红）':'（已全部满1年）'}。
    </div>`;
  }
  html += `<div class="note-footer">
    <b>红利税规则</b>：派息时全额发放，<b>卖出时</b>才按该批股份的持股期限补扣。持股满1年免税、1个月~1年补10%、1个月内补20%。
    <b>免税起始日为买入满1年的次日</b>（如 1月1日买入，次年 1月2日起卖出才免税）。
    <b>从未分红或分红前已买入未持仓的批次，卖出不产生红利税。</b>
  </div>`;
  box.innerHTML = html;
  applyBarWidths(box);
}

// 买入行的批次标注：该笔买入对应哪个批次、何时免税
function lotHintFor(t, st){
  if(t.op!=='买入' && t.op!=='入账') return '';
  if(!st) return '';
  // 找买入日匹配的批次（同日多笔可能合并，按数量近似匹配）
  const l = (st.lots||[]).find(x=>x.buy_date===t.trade_date);
  if(!l) return '';
  if(l.has_div===false) return `<span class="taxnodiv">无分红·无税</span>`;
  const soon = (!l.is_free && l.days_to_free!=null && l.days_to_free<=30);
  const c = l.is_free?'lotfree':(soon?'lotfree':(l.is_half?'lothalf':'lotfull'));
  const rest = l.is_free ? '已免税' : (l.days_to_free===0 ? '明天起免税' : `距免税 ${daysCn(l.days_to_free)}`);
  return `${lotTag(l)} <span class="${c} fs12">${esc(l.free_date)} · ${rest}</span>`;
}

// 卖出行的税务提示：这一笔卖了什么税负的批次
function sellHint(t, st){
  if(t.op!=='卖出' || !st) return '';
  if(st.free_qty>=st.qty) return `<span class="taxfree">全部免税</span>`;
  return '';
}

// 详情页请求序号：每次 openStock 递增，响应回来时若已不是最新请求就丢弃，
// 避免快速切换标的时，先发出但后返回的响应覆盖当前股票的数据。
let DETAIL_REQ = 0;

async function openStock(code, name, fromPop){
  CURSTOCK = {code, name};
  CALC_QTY = 0; CALC_PRICE = 0;  // 切换标的时重置计算器
  TAX = null;                     // 清掉上一只票的税批次，防止计算器读到旧数据
  const myReq = ++DETAIL_REQ;
  // 地址栏同步：fromPop=true 时是前进/后退触发，不再写历史
  if(!fromPop && code){
    if(code !== urlCode()) syncURL(code, false);
  }
  $('tabStock').style.display = 'block';
  setView('detail');
  $('dName').textContent = name || '—';
  $('dCode').textContent = code;
  $('dAcctTags').innerHTML = '';
  $('dLoading').style.display='block';
  $('dContent').style.display='none';
  $('dLoading').textContent='正在加载 '+code+' 的流水…';
  clearErr();

  // 持仓部分可立即渲染（已在前一视图加载过）
  try{
    const url = API_TRADES + '?code=' + encodeURIComponent(code) + '&limit=2000';
    const [d, tx] = await Promise.all([fetchJSON(url), loadTaxFor(code)]);
    // 过期响应：期间已切到别的标的，直接丢弃
    if(myReq !== DETAIL_REQ) return;
    DTRADES = d.trades || [];
    TAX = tx;
    DONE.detail = true;
    initDetailOptions();
    $('dAcct').value=''; $('dOp').value=''; $('dStart').value=''; $('dEnd').value='';
    DHOLD_ACCT = '';
    $('dLoading').style.display='none';
    $('dContent').style.display='block';
    renderDetail();
  }catch(e){
    if(myReq !== DETAIL_REQ) return;
    $('dLoading').style.display='none';
    if(!handleAuth(e)) showErr('流水加载失败：'+e.message);
  }
}

// 严格 CSP：进度条宽度通过 CSSOM 设置，不用内联 style 属性
function applyBarWidths(root){
  root.querySelectorAll('.barfill[data-w]').forEach(el=>{
    el.style.width = el.dataset.w + '%';
  });
}

// ================= 事件绑定 =================
$('tokenBtn').onclick=()=>{ $('tokenInput').value=getToken(); $('tokenbar').classList.add('show'); $('tokenInput').focus(); };
$('tokenCancel').onclick=()=>$('tokenbar').classList.remove('show');
$('tokenSave').onclick=async ()=>{
  const v=$('tokenInput').value.trim(); if(!v) return;
  localStorage.setItem(TKEY,v);
  $('tokenbar').classList.remove('show');
  DONE.cost=false; DONE.detail=false;
  if(CUR==='cost') loadCost();
};
$('refreshBtn').onclick=()=>{
  if(CUR==='cost') loadCost();
  else if(CURSTOCK) openStock(CURSTOCK.code, CURSTOCK.name);
};

// 返回持仓列表（同时把地址栏还原成不带 code 的地址）
$('backBtn').onclick=()=>{
  if(urlCode()) syncURL('', false);
  setView('cost');
};

// 顶部标签：只有打开过个股详情才会出现「股票详情」标签
$('tabCost').onclick=()=>{
  if(urlCode()) syncURL('', false);
  setView('cost');
};
$('tabStock').onclick=()=>{
  if(CURSTOCK){
    if(urlCode()!==CURSTOCK.code) syncURL(CURSTOCK.code, false);
    setView('detail');
  }
};

// 浏览器前进/后退：按地址栏的 code 还原视图（不新增历史记录）
window.addEventListener('popstate', ()=>{
  const code = urlCode();
  if(code){
    const h = RAW.find(x=>x.code===code);
    const name = h ? h.name : (CURSTOCK && CURSTOCK.code===code ? CURSTOCK.name : code);
    openStock(code, name, true);
  }else{
    setView('cost');
  }
});

// 成本视图
document.querySelectorAll('#costTabs .tab').forEach(t=>t.onclick=()=>{
  document.querySelectorAll('#costTabs .tab').forEach(x=>x.classList.remove('active'));
  t.classList.add('active'); VIEW=t.dataset.view; renderCostAcctTabs(); renderCost();
});
$('costSearch').oninput=e=>{ QUERY=e.target.value; renderCost(); };

// 详情视图筛选
$('dAcct').onchange=renderDTrades;
$('dOp').onchange=renderDTrades;
$('dStart').onchange=renderDTrades;
$('dEnd').onchange=renderDTrades;
$('dReset').onclick=()=>{
  $('dAcct').value=''; $('dOp').value=''; $('dStart').value=''; $('dEnd').value='';
  DHOLD_ACCT = '';
  renderDTrades();
  if(CURSTOCK) renderDHold(stockHoldings(CURSTOCK.code));
};
$('tokenInput').addEventListener('keydown',e=>{ if(e.key==='Enter') $('tokenSave').click(); });

// ================= 盘中自动刷新 =================
// 只在 A 股交易时段（工作日 9:15-15:05）自动刷新，30 秒一次；
// 页面切到后台时暂停，避免无谓请求。
const RT_INTERVAL = 30000;
let rtTimer = null;

function inTradingHours(){
  const d = new Date();
  const wd = d.getDay();
  if(wd===0 || wd===6) return false;
  const m = d.getHours()*60 + d.getMinutes();
  return (m >= 9*60+15 && m <= 15*60+5);
}

async function silentRefresh(){
  if(document.hidden) return;
  if(!inTradingHours()) return;
  if(!DONE.cost || !getToken()) return;
  try{
    const d = await fetchJSON(API_COST);
    RAW = d.holdings || [];
    ACCTS = d.accounts || [];
    COST_STAMP = buildStamp(d);
    $('stamp').textContent = COST_STAMP;
    renderCost();
    if(CUR === 'detail' && CURSTOCK){
      renderDHold(stockHoldings(CURSTOCK.code));
      // 持仓价变，计算器同步更新：只在上下文变化时局部刷新，避免打断用户输入
      const old = CALC_CTX;
      const ctx = calcContext();
      if(!old || !ctx || old.totalQty!==ctx.totalQty || old.defPrice!==ctx.defPrice){
        renderCalc();
      }else{
        CALC_CTX = ctx;
        renderCalcResult();
      }
    }
  }catch(e){ /* 静默失败，不打扰用户 */ }
}

function startAutoRefresh(){
  if(rtTimer) clearInterval(rtTimer);
  rtTimer = setInterval(silentRefresh, RT_INTERVAL);
}
document.addEventListener('visibilitychange', ()=>{ if(!document.hidden) silentRefresh(); });

// ================= 启动 =================
(async function main(){
  if(!getToken()){ needToken(); return; }
  // 支持 ?code=600519 直接打开某只股票详情（可刷新、可分享链接）
  const code = urlCode();
  await loadCost();
  startAutoRefresh();
  if(code && DONE.cost){
    const h = RAW.find(x=>x.code===code);
    // 首次进入用 replaceState，避免在历史里多压一条相同记录
    openStock(code, h ? h.name : code, true);
    history.replaceState({code}, '', '?code=' + encodeURIComponent(code));
  }else{
    history.replaceState({code:''}, '', location.pathname);
  }
})();