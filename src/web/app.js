import {editRegistry} from './editor.js';
import {startSelection,selectionMode} from './selector.js';
const $=id=>document.getElementById(id);
function el(tag,cls='',text=''){
 const e=document.createElement(tag);e.className=cls;e.textContent=text;return e;
}
const glyphs={
 search:'M18 10a8 8 0 1 1-16 0 8 8 0 1 1 16 0 M16 16l6 6',
 layers:'m12 3 10 5-10 5L2 8zM2 12l10 5 10-5M2 16l10 5 10-5',
 settings:'M3 6h4m4 0h10M3 18h10m4 0h4M7 3v6m10 6v6M3 12h10m4 0h4m-8-3v6',
 moon:'M21 13A9 9 0 1 1 11 3a8 8 0 0 0 10 10Z',
 fold:'m7 4 5 5 5-5M7 20l5-5 5 5',edit:'M15 5l4 4M3 21l5-1L21 7l-4-4L4 16z',
 refresh:'M20 7a9 9 0 1 0 1 9M20 2v6h-6',reset:'M4 10a8 8 0 1 1 1 7M4 4v6h6',
 star:'m12 2 3 6.5 7 1-5 5 1 7-6-3.5L6 21.5l1-7-5-5 7-1z',
 play:'M6 4v16l14-8z',stop:'M5 5h14v14H5z',
 copy:'M9 9h12v12H9zM15 5V3H3v12h2',
 open:'M14 3h7v7m0-7L10 14m0-9H4v15h15v-6',close:'M6 6l12 12M6 18 18 6',
 right:'m9 6 6 6-6 6',down:'m6 9 6 6 6-6',
 folder:'M2 5h8l2 2h10v13H2z',
 file:'M5 3h10l4 4v14H5zM9 12h6m-6 4h4',
}
function icon(name){
 const ns='http://www.w3.org/2000/svg',svg=document.createElementNS(ns,'svg'),path=document.createElementNS(ns,'path');
 for(const [k,v] of Object.entries({viewBox:'0 0 24 24',fill:'none',stroke:'currentColor','stroke-width':'1.8','stroke-linejoin':'round','stroke-linecap':'round','aria-hidden':'true'}))svg.setAttribute(k,v);
 path.setAttribute('d',glyphs[name]);svg.append(path);return svg
}
document.querySelectorAll('[data-icon]').forEach(e=>{
 if(!e.textContent&&e.title)e.setAttribute('aria-label',e.title);
 e.prepend(icon(e.dataset.icon))
})
let token='',config=null,rev='',invalid='',selected='',app=null,form=null,states=[],logType='run',previewId=0;
const drafts=new Map(),settings=new Map(),local={},busy=new Set();
const expanded=new Set(local.expanded||['Themes','themes.rights']),favorites=new Set(local.favorites||[]);
const labels={running:'Работает',external:'Внешний процесс',occupied:'Порт занят',stopped:'Остановлено',missing:'Проект недоступен',error:'Ошибка',starting:'Запускается',detached:'Вне реестра',busy:'Выполняется'};
const stateOf=a=>states.find(s=>s.id===a.id)||{state:'stopped'};
const live=s=>s.state==='running'||s.state==='external';
let prefTimer,initialPrefs=false,baseline={},pending=Promise.resolve();
function pref(){
 if(!initialPrefs)return;
 clearTimeout(prefTimer);
 prefTimer=setTimeout(()=>{
  const values={...local,expanded:[...expanded],favorites:[...favorites]};
  const data=Object.fromEntries(Object.entries(values).filter(([k,v])=>JSON.stringify(v)!==JSON.stringify(baseline[k])));
  if(!Object.keys(data).length)return;
  baseline=values;
  pending=pending.then(()=>rpc('set-preferences',{data})).catch(e=>{baseline={};notify(e.message)})
 },180)
}
async function loadPrefs(){
 const {settings,warning}=await rpc('preferences');
 Object.assign(local,settings);
 for(const [key,set] of [['favorites',favorites],['expanded',expanded]])if(local[key]){set.clear();local[key].forEach(id=>set.add(id))}
 if(local.width)document.documentElement.style.setProperty('--side',local.width+'px');
 document.documentElement.classList.toggle('dark',local.dark??matchMedia('(prefers-color-scheme:dark)').matches);
 if(warning)notify(warning);
 baseline={...local,expanded:[...expanded],favorites:[...favorites]};initialPrefs=true
}
const run=fn=>async(...args)=>{try{return await fn(...args)}catch(e){notify(e.message)}};
function button(text,fn,cls=''){let b=el('button',cls,text);b.onclick=run(fn);return b}
let toastTimer;
function notify(msg){$('toast').textContent=msg;$('toast').hidden=false;clearTimeout(toastTimer);toastTimer=setTimeout(()=>$('toast').hidden=true,5000)}
function alertUser(message){$('alert').textContent=message;$('alert').hidden=!message}
async function request(path,data){
 const headers={'X-Clayzor-Client':'launcher'};
 if(token)headers['X-Clayzor-Session']=token;
 const opts={headers,cache:'no-store'};
 if(data){headers['Content-Type']='application/json';opts.method='POST';opts.body=JSON.stringify(data)}
 const res=await fetch('/api/'+path,opts),v=await res.json();
 if(!res.ok){if(res.status===403)token='';throw Error(v.error||'Ошибка обмена с Launcher')}
 return v
}
const rpc=(action,args={})=>request('command',{action,...args});
function flat(items){return items.flatMap(x=>x.children?flat(x.children):[x])}
function locate(id){
 for(const a of config?.apps||[]){
  const f=flat(a.forms).find(x=>x.id===id);
  if(f||a.id===id)return [a,f||flat(a.forms).find(x=>x.id===a.home)]
 }
 return []
}
function select(id,remember=true){
 [app,form]=locate(id);
 if(!app){app=config?.apps[0];form=app&&flat(app.forms).find(x=>x.id===app.home)}
 selected=form?.id||app?.id||'';if(remember)local.selected=selected;
 if(app&&remember){
  expanded.add(app.id);
  function reveal(items){
   for(const node of items){
    if(node.id===selected)return true;
    if(node.children&&reveal(node.children)){expanded.add(node.id);return true}
   }
   return false
  }
  reveal(app.forms)
 }
 if(remember)pref();tree();
 revealActive();
 for(const id of ['folder','ide','state'])$(id).hidden=!app;
 $('process').hidden=!app;$('formArea').hidden=!form;
 $('crumb').textContent=app?[app.id,...(form?[form.path]:[])].join('   ·   '):'Реестр';
 $('title').textContent=form?.title||app?.title||'Добавьте приложение';
 $('star').hidden=!form;$('star').classList.toggle('active',favorites.has(selected));
 $('star').title=favorites.has(selected)?'Убрать из избранного':'Добавить в избранное';
 $('star').setAttribute('aria-label',$('star').title);
 if(!app)return;
 if(!settings.has(app.id))settings.set(app.id,{port:stateOf(app).actual||app.port,config:app.configuration||'Debug',build:true});
 const opt=settings.get(app.id);
 $('port').value=opt.port;$('config').value=opt.config;$('build').checked=opt.build;
 $('preset').replaceChildren(new Option('Свои значения',''),...(form?.presets||[]).map(x=>new Option(x.title,x.id)));
 $('preset').hidden=!form?.presets?.length;
 if(form){if(!drafts.has(selected))drafts.set(selected,{values:{},preset:''});fields()}
 showState();showLog();
}
function revealActive(){
 const nav=$('tree'),a=nav.querySelector('.active');
 if(!a)return;
 const r=a.getBoundingClientRect(),box=nav.getBoundingClientRect();
 if(r.bottom>box.bottom)nav.scrollTop+=r.bottom-box.bottom;
 if(r.top<box.top)nav.scrollTop-=box.top-r.top
}
function tree(){
 const nav=$('tree'),top=nav.scrollTop,focus=nav.contains(document.activeElement)?document.activeElement.dataset.node:null;
 nav.replaceChildren();
 const q=$('find').value.trim().toLowerCase(),filter=$('filter').value;
 const match=f=>!q||JSON.stringify(f).toLowerCase().includes(q);
 const keep=f=>f.children?f.children.some(keep):match(f)&&(filter!=='fav'||favorites.has(f.id))&&(filter!=='recent'||local.recent?.includes(f.id));
 function row(x,depth,isApp=false){
  const children=isApp?x.forms:x.children,branch=!!children?.length;
  const open=q||filter==='fav'||filter==='recent'||expanded.has(x.id);
  const line=el('div','row'+(isApp?' app':'')+(selected===x.id?' active':''));
  line.style.setProperty('--indent',Math.min(depth,5)*14+'px');
  function toggle(){if(open)expanded.delete(x.id);else expanded.add(x.id);pref();tree()}
  if(branch){
   let arrow=button('',toggle,'twist');arrow.append(icon(open?'down':'right'));arrow.setAttribute('aria-expanded',!!open);
   arrow.dataset.node='fold-'+x.id;arrow.title=(open?'Свернуть ':'Раскрыть ')+x.title;arrow.setAttribute('aria-label',arrow.title);line.append(arrow)
  }else line.append(el('span','spacer'));
  const b=button('',!isApp&&children?toggle:()=>select(x.id),'node');b.dataset.node=x.id;
  b.title=x.title+(x.path?' · '+x.path:'');
  if(isApp){
   const s=stateOf(x),dot=el('span','dot '+(s.busy?'busy':s.state));dot.title=labels[s.state];b.append(dot,el('span','name',x.id),el('span','port',String(s.actual||x.port)));
   b.title+=' · '+labels[s.state]
  }else b.append(icon(children?'folder':'file'),el('span','name',x.title));
  if(selected===x.id)b.setAttribute('aria-current','page');
  line.append(b);nav.append(line);
  if(branch&&open)for(const child of children)if(keep(child)||isApp&&match({id:x.id,title:x.title})&&!['fav','recent'].includes(filter))row(child,depth+1);
 }
 for(const a of config?.apps||[]){
  const s=stateOf(a);
  if(filter==='live'&&!live(s)||filter==='off'&&s.state!=='stopped'||filter==='problem'&&!['missing','occupied','error','detached'].includes(s.state))continue;
  if((q||filter==='fav'||filter==='recent')&&!a.forms.some(keep)&&(!match({id:a.id,title:a.title})||['fav','recent'].includes(filter)))continue;
  row(a,0,true)
 }
 for(const d of states.filter(x=>x.state==='detached'&&match(x))){
  const action=button(d.id+' · PID '+d.pid+' · Остановить',async()=>{
   if(confirm('Остановить ранее запущенный экземпляр '+d.id+' с PID '+d.pid+'?')){await rpc('stop',{id:d.id});await syncStatus()}
  },'danger');
  action.title=d.note;nav.append(action)
 }
 if(!nav.childElementCount)nav.append(el('p','muted','Нет подходящих записей'));
 nav.scrollTop=top;
 if(focus)Array.from(nav.querySelectorAll('button')).find(b=>b.dataset.node===focus)?.focus({preventScroll:true})
}
function updateHint(){
 const url=$('link').dataset.url;
 const mode=form?.selector&&url&&selectionMode(url,app.id);
 $('returns').hidden=!mode&&!$('receipts').childElementCount;
 $('open').lastChild.textContent=mode?'Проверить выбор':'Открыть форму';
 $('hint').textContent=!url?'':mode?'Результат появится в панели проверки':live(stateOf(app))?'Приложение уже запущено':'Приложение запустится перед открытием';
}
function receiveSelection(tab,url,name,id){
 const panel=el('div','receipt');
 const title=el('strong','',name+' · '+new Date().toLocaleTimeString('ru'));
 const initial=el('span'),state=el('span'),result=el('pre');result.hidden=true;
 const close=button('Отменить вызов',()=>{cancel();state.textContent='Отменено';close.remove();panel.dataset.closed='1'});
 panel.append(title,initial,state,result,close);$('receipts').prepend(panel);
 const cancel=startSelection(tab,url,id,event=>{
  if(event.initial!==undefined)initial.textContent='Предвыбор: '+(event.initial||'нет');
  if(event.state)state.textContent=event.state;
  if(event.value!==undefined){result.hidden=false;result.textContent=JSON.stringify(event.value,null,2)}
  if(event.closed){panel.dataset.closed='1';close.remove()}
 },{dropFirst:$('dropAck').checked})
}
$('clearResponses').onclick=()=>{$('receipts').querySelectorAll('[data-closed]').forEach(x=>x.remove());updateHint()};
function showState(){
 $('summary').textContent='Запущено '+states.filter(live).length+' из '+(config?.apps.length||0);
 if(!app)return
 const primary=stateOf(app),opt=settings.get(app.id);
 const alt=primary.instances?.find(i=>i.port===opt?.port);
 const s=alt?{...primary,actual:alt.port,pid:alt.pid,started:alt.started,owned:false,state:'external',source:alt.source,configuration:null,freshness:'unknown'}:primary;
 const active=s.busy||busy.has(app.id),code=active?'busy':s.state;
 $('state').replaceChildren(el('span','dot '+code),document.createTextNode(labels[code]));
 const info=['Порт в реестре '+app.port,s.actual?'Слушает '+s.actual:'',s.pid?'PID '+s.pid:'',s.started?'С '+new Date(s.started).toLocaleTimeString('ru'):'',s.configuration,{unknown:'Версия неизвестна',current:'Сборка актуальна',stale:'Есть изменения'}[s.freshness],s.note];
 updateHint();
 $('details').textContent=info.filter(Boolean).join('   ·   ');
 const panel=$('instances'),links=[...(primary.instances||[])];
 if(primary.owned&&links.length)links.unshift({port:primary.actual,pid:primary.pid,source:'own',directory:app.project});
 panel.hidden=links.length===0;
 panel.replaceChildren(...links.map(i=>{
  const label={project:'Локальный проект',worktree:'Другая рабочая копия',output:'Внешняя сборка',own:'Запущено Launcher'}[i.source];
  const b=button(label+' · '+i.port+' · PID '+i.pid+' · '+i.directory,()=>{
   opt.port=i.port;opt.manual=true;$('port').value=i.port;preview()
  },i.port===Number($('port').value)?'active':'');
  b.title=i.directory;return b
 }));
 const deps=new Set(app.dependencies||[]);
 const related=[...new Set([...deps,...(app.uriBindings||[]).map(b=>b.app)])].filter(k=>k!==app.id&&!live(stateOf({id:k})));
 const box=$('related');box.hidden=!related.length;box.replaceChildren();
 if(related.length){
  box.append('Связанные приложения: ');
  for(const id of related){
   const dep=stateOf({id});
   const b=button(id+' · '+labels[dep.state],()=>select(id));
   b.title=deps.has(id)?'Обязательная зависимость':'Необязательная ссылка';
   box.append(b)
  }
  const stopped=related.filter(id=>stateOf({id}).state==='stopped');
  if(stopped.length)box.append(button('Запустить доступные',()=>groups(stopped)))
 }
 $('start').disabled=!!(active||invalid||live(s)||['missing','occupied'].includes(s.state));
 $('stop').disabled=$('restart').disabled=!!(active||invalid||!s.owned);
 $('cancel').hidden=!active;
 $('externalStop').hidden=!!active||s.state!=='external'||!s.actual||s.source!=='project'||s.actual!==app.port;
 $('externalStop').title='Только с отдельным подтверждением владельца Windows';
 $('stop').hidden=!$('externalStop').hidden;
 $('open').disabled=!!(active||invalid||!$('link').dataset.url||s.state==='occupied'||s.state==='missing');
 $('copy').disabled=!$('link').dataset.url;
}
function fields(){
 const draft=drafts.get(selected),area=$('fields');area.replaceChildren();$('preset').value=draft.preset;
 const scenario=form.presets?.find(x=>x.id===draft.preset);
 for(const p of form.parameters||[]){
  const box=el('div','field'),label=el('label'),check=el('input');check.type='checkbox';
  box.dataset.key=p.key;
  const base=scenario?.values?.[p.key]??p.default;
  const v=Object.hasOwn(draft.values,p.key)?draft.values[p.key]:base;
  check.checked=!!(p.required||p.in==='path'||v!=null);check.disabled=!!(p.required||p.in==='path');
  check.setAttribute('aria-label','Передавать '+p.label);
  label.append(check,document.createTextNode(p.label+(check.disabled?' *':'')));
  const input=el(p.type==='enum'||p.type==='bool'?'select':'input');input.setAttribute('aria-label',p.label);
  if(input.tagName==='SELECT'){for(const x of p.options||['true','false'])input.add(new Option(x,x))}
  else{input.placeholder=p.key;if(p.type==='date')input.type='date';if(p.type==='int')input.inputMode='numeric'}
  input.disabled=!check.checked;
  if(v!=null)input.value=String(v);
  function update(){input.disabled=!check.checked;draft.values[p.key]=check.checked?input.value:null;preview()}
  check.onchange=()=>{update();if(check.checked)input.focus()};
  input.oninput=update;input.onkeydown=e=>{if(e.key==='Enter'&&!$('open').disabled)$('open').click()};
  if(check.checked)draft.values[p.key]=input.value;
  const detail=el('small','',p.key+' · '+p.description);detail.title=detail.textContent;
  box.append(label,input,detail);area.append(box)
 }
 if(!area.childElementCount)area.append(el('span','muted','Для этой формы параметры не нужны.'));
 preview()
}
function options(){
 const port=Number($('port').value);
 if(!Number.isInteger(port)||port<1||port>65535)throw Error('Порт должен быть от 1 до 65535');
 return {port,configuration:$('config').value,build:$('build').checked,revision:rev}
}
const formRequest=()=>({...options(),...drafts.get(selected),id:selected});
async function preview(){
 const generation=++previewId;
 const link=$('link');link.dataset.url='';link.classList.remove('invalid');showState();
 if(!form)return;
 try{
  const args=formRequest(),v=await rpc('preview',args);
  if(generation!==previewId)return;
  link.textContent=link.dataset.url=v.url;
  updateHint();
 }catch(e){if(generation!==previewId)return;link.textContent=e.message;link.classList.add('invalid');$('hint').textContent=''}
 showState()
}
async function showLog(){
 if(!app)return;
 const id=app.id,kind=logType;
 for(const k of ['run','build'])$(k+'Log').classList.toggle('active',k===kind);
 $('diagnose').classList.toggle('active',kind==='diagnose');
 try{
  const data=await rpc(kind==='diagnose'?'diagnose':'logs',{id,kind,tail:150});
  if(id!==app?.id||kind!==logType)return;
  const value=kind==='diagnose'?data.map(x=>[x.code,x.path,x.detail].join('   ')).join('\n'):data.join('\n');
  const log=$('log'),text=value||'Журнал пока пуст. Здесь появится вывод '+(kind==='build'?'сборки.':'приложения.');
  if(log.textContent!==text){log.textContent=text;log.scrollTop=log.scrollHeight}
 }catch(e){if(id===app?.id&&kind===logType)$('log').textContent=e.message}
}
function setLog(kind){logType=kind;showLog()}
async function operate(action){
 const id=app.id,formId=selected,formName=form?.title;
 if(action==='cancel'){await rpc('cancel',{id});return}
 const args=action==='open'?formRequest():{...options(),id};
 const selector=form?.selector&&action==='open'&&selectionMode($('link').dataset.url,id);
 const separate=action==='open'&&!!local.browser&&!selector;
 if(separate)args.kind='browser';
 let tab=action==='open'&&!separate?window.open('about:blank','_blank'):null;
 if(action==='open'&&!tab&&!separate){notify('Разрешите всплывающие окна или скопируйте URL');return}
 if(tab){tab.document.title='Запуск…';tab.document.body.textContent='Ожидаем готовности приложения…'}
 busy.add(id);showState();if(action!=='stop')setLog(args.build&&!live(stateOf(app))?'build':'run');
 try{
  const result=await rpc(action,args);
  if(tab){
   if(selector)receiveSelection(tab,result.url,formName,id);
   else{tab.opener=null;tab.location.replace(result.url)}
  }
  if(action==='open'){
   local.recent=[formId,...(local.recent||[]).filter(x=>x!==formId)].slice(0,20);pref()
  }else notify(id+' · '+(action==='stop'?'остановлено':'готово'));
  setLog('run')
 }catch(e){tab?.close();throw e}finally{busy.delete(id);await syncStatus();showState()}
}
async function syncStatus(){
 const next=await rpc('status');
 if(JSON.stringify(next)!==JSON.stringify(states)){
  states=next;tree();
  if(app){
   const opt=settings.get(app.id),st=stateOf(app);
   if(opt&&!opt.manual&&st.state==='external'&&st.actual&&opt.port!==st.actual){
    opt.port=st.actual;$('port').value=st.actual;preview()
   }
  }
  showState()
 }
}
async function refresh(force=false){
 const previous=rev,old=config;
 const state=await rpc(force?'reload':'config');invalid=state.error||'';
 alertUser(invalid||((state.config?.server.port&&String(state.config.server.port)!==location.port)?'Порт Launcher в реестре изменён. Чтобы применить его, завершите диспетчер и откройте Launcher заново.':''));
 if(!state.config){select('',false);$('groups').disabled=true;return}
 $('groups').disabled=!!invalid;
 rev=state.revision;config=state.config;
 if(previous!==rev||force){
  const active=document.activeElement,field=active.closest('.field')?.dataset.key;
  const selection=field?[active.selectionStart,active.selectionEnd]:null;
  if(old&&previous!==rev&&$('dialog').open&&$('editNote')){
   const warning=$('editNote');
   if(warning){warning.className='danger';warning.textContent='Файл изменился извне. Скопируйте свои правки и перечитайте реестр.'}
  }
  if(old&&previous!==rev&&form){
   const [,next]=locate(selected);
   if(!next||JSON.stringify(form.parameters)!==JSON.stringify(next.parameters)||JSON.stringify(form.presets)!==JSON.stringify(next.presets)){
    notify('Открытая форма изменилась. Проверьте поля и выбранный сценарий.');
    const draft=drafts.get(selected);
    if(next&&draft){
     if(!next.presets?.some(x=>x.id===draft.preset))draft.preset='';
     for(const key of Object.keys(draft.values))if(!next.parameters?.some(x=>x.key===key))delete draft.values[key]
    }
   }
  }
  if(old)for(const a of config.apps){
   const prior=old.apps.find(x=>x.id===a.id),opt=settings.get(a.id);
   if(prior&&opt&&opt.port===prior.port)opt.port=a.port;
   if(prior&&opt&&opt.config===(prior.configuration||'Debug'))opt.config=a.configuration||'Debug'
  }
  select(selected||local.selected||'themes.assignments',false)
  if(field){
   const target=Array.from($('fields').children).find(x=>x.dataset.key===field)?.querySelector(active.type==='checkbox'?'input[type=checkbox]':'input:not([type=checkbox]),select');
   target?.focus({preventScroll:true});
   if(target?.type==='text'&&selection[0]!=null)target.setSelectionRange(...selection);
  }
 }
 showState();
}
async function poll(){
 try{
  if(!token){
   const s=await request('session');token=s.key;
   $('info').textContent='localhost:'+s.port+'   ·   v'+s.version;
   if(!initialPrefs)await loadPrefs();
   await refresh(true)
  }else{
   const state=await request('revision');
   if(state.revision!==rev||(state.error||'')!==invalid)await refresh()
  }
  if(config){await syncStatus();if(logType!=='diagnose')await showLog()}
  $('connection').textContent='Диспетчер подключён';$('connection').className='online'
 }catch(e){$('connection').textContent='Нет связи с диспетчером';$('connection').className='';alertUser(e.message);token=''}
 setTimeout(poll,850)
}
function modal(title){
 $('modalTitle').textContent=title;
 const dialog=$('dialog');
 dialog.style.removeProperty('left');dialog.style.removeProperty('top');dialog.style.removeProperty('margin');
 $('content').replaceChildren();
 if(!dialog.open)dialog.showModal();
 return $('content')
}
function editor(){
 const root=modal('Редактор реестра');
 if(!config){root.append(el('p','danger','Исправьте launcher.json и обновите конфигурацию.'));return}
 editRegistry({original:config,base:rev,root,rpc,el,selected,close:()=>$('dialog').close(),done:async()=>{await refresh(true);notify('Реестр обновлён')}})
}
function groups(subset){
 const root=modal('Группы приложений');
 const list=el('div','group-list'),select=el('select');select.setAttribute('aria-label','Группа');
 select.add(new Option('Все приложения',''));
 for(const g of config.groups)select.add(new Option(g.title,g.id));
 const report=el('div','muted','Остановка доступна только для процессов Launcher.');
 function draw(){
  list.replaceChildren();
  const ids=Array.isArray(subset)?subset:config.groups.find(x=>x.id===select.value)?.apps;
  for(const a of config.apps){
   const label=el('label','inline'),check=el('input');check.type='checkbox';check.value=a.id;check.checked=!ids||ids.includes(a.id);
   label.append(check,document.createTextNode(a.id+' · '+a.title+' — '+labels[stateOf(a).state]));list.append(label)
  }
 }
 select.onchange=()=>{subset=null;draw()};draw();
 const actions=el('div','actions');
 const execute=async action=>{
  const ids=[...list.querySelectorAll('input:checked')].map(e=>e.value);
  if(!ids.length){report.textContent='Выберите приложения';return}
  if(action==='stop-group'){
   const owned=ids.filter(id=>states.some(s=>s.id===id&&s.owned));
   if(!owned.length){report.textContent='Собственных процессов нет';return}
   if(!confirm('Остановить '+owned.join(', ')+'?'))return
  }
  actions.inert=true;report.textContent='Выполняется…';
  try{
   const result=await rpc(action,{id:'batch',ids,build:$('build').checked,revision:rev});
   report.replaceChildren(...result.steps.map(x=>el('div',x.error?'danger':'',x.id+' — '+(x.error||({ready:'готово',external:'внешний процесс',skipped:'пропущено',stopped:'остановлено'}[x.state])))))
  }catch(e){report.textContent=e.message}finally{actions.inert=false}
 };
 actions.append(button('Остановить',()=>execute('stop-group')),button('Запустить',()=>execute('start-group'),'primary'));
 root.append(select,list,report,actions)
}
async function settingsDialog(){
 const root=modal('Настройки');
 const env=await rpc('desktop');
 for(const [key,title,list] of [
  ['browser','Браузер для запуска и прямых ссылок',{chrome:'Google Chrome',edge:'Microsoft Edge',firefox:'Firefox'}],
  ['ide','Среда разработки',{code:'Visual Studio Code',visualstudio:'Visual Studio',rider:'JetBrains Rider'}]]){
  const label=el('label','',title),select=el('select');
  select.add(new Option(key==='browser'?'По умолчанию':'Автоматически',''));
  for(const [id,name]of Object.entries(list)){
   const option=new Option(name+(env.available[id]?'':' · не найдена'),id);
   option.disabled=!env.available[id];select.add(option)
  }
  select.value=local[key]||'';select.onchange=()=>{local[key]=select.value;pref()};label.append(select);root.append(label)
 }
 root.append(el('span','muted','Окна выбора открываются в текущем браузере для обмена результатом.'));
 const start=el('label','inline'),check=el('input');check.type='checkbox';check.checked=env.autostart;check.disabled=!!env.warning;
 check.onchange=async()=>{
  check.disabled=true;
  try{check.checked=await rpc('autostart',{data:check.checked})}
  catch(e){check.checked=!check.checked;notify(e.message)}finally{check.disabled=false}
 };
 start.append(check,'Запускать диспетчер при входе в Windows');root.append(start);
 if(env.warning)root.append(el('span','danger',env.warning));
 root.append(el('span','muted',env.tray?'Значок в области уведомлений активен':'Область уведомлений недоступна'));
 root.append(button('Сверить реестр с исходниками',async()=>{
   const report=await rpc('scan');
   const pane=modal('Сверка маршрутов');
   pane.append(el('div','', 'Форм '+report.forms+' · Зарегистрировано '+report.matched+' из '+report.routes+' маршрутов'));
   const labels={missing:'Не добавлена',stale:'Нет в исходниках',unavailable:'Нет доступа',soap:'Служба SOAP',endpoint:'Обработчик','error-page':'Страница ошибки'};
   for(const issue of report.findings){
    const row=el('div','scan');row.append(el('strong','',issue.app+' · '+issue.path),el('span','muted',labels[issue.kind]+' · '+issue.source));pane.append(row)
   }
 }));
 const strip=el('div','line');
 strip.append(el('span','','Тема интерфейса'),button('Сменить тему',()=>$('theme').click()));
 root.append(strip,button('Очистить историю форм',()=>{local.recent=[];pref();tree();$('dialog').close()}),
 button('Завершить диспетчер',async()=>{
  await rpc('shutdown');$('dialog').close()
 }),'Приложения продолжат работать после выхода из Launcher.')
}
function drag(node,start,move){
 node.onpointerdown=e=>{
  if(e.target.closest('button')||e.button!==0)return;
  node.setPointerCapture(e.pointerId);const context=start(e);
  node.onpointermove=ev=>move(ev,context);node.onlostpointercapture=()=>node.onpointermove=null
 }
}
drag($('dialog').firstElementChild,e=>{const r=$('dialog').getBoundingClientRect();return [e.clientX-r.left,e.clientY-r.top]},(e,[x,y])=>{
 const dlg=$('dialog');dlg.style.margin='0';
 dlg.style.left=Math.max(0,Math.min(innerWidth-dlg.offsetWidth,e.clientX-x))+'px';
 dlg.style.top=Math.max(0,Math.min(innerHeight-dlg.offsetHeight,e.clientY-y))+'px'
});
function side(w){local.width=Math.max(245,Math.min(innerWidth*.45,w));document.documentElement.style.setProperty('--side',local.width+'px');pref()}
drag($('divider'),()=>0,e=>side(e.clientX));
$('divider').onkeydown=e=>{if(['ArrowRight','ArrowLeft'].includes(e.key))side($('divider').getBoundingClientRect().left+(e.key==='ArrowRight'?15:-15))};
if(local.width)side(local.width);
document.documentElement.classList.toggle('dark',local.dark??matchMedia('(prefers-color-scheme:dark)').matches);
$('theme').onclick=()=>{local.dark=document.documentElement.classList.toggle('dark');pref()};
$('find').oninput=()=>{tree();if(!$('find').value)revealActive()};$('filter').onchange=()=>{tree();revealActive()};
$('tree').onkeydown=e=>{
 const buttons=Array.from($('tree').querySelectorAll('button.node'));
 const active=e.target.closest('.row')?.querySelector('.node'),i=buttons.indexOf(active);
 if(i<0)return;
 if(e.key==='ArrowDown'||e.key==='ArrowUp'){
  e.preventDefault();buttons[Math.max(0,Math.min(buttons.length-1,i+(e.key==='ArrowDown'?1:-1)))].focus()
 }
 if(e.key==='ArrowLeft'||e.key==='ArrowRight'){
  const arrow=active.closest('.row').querySelector('.twist');
  if(arrow&&arrow.getAttribute('aria-expanded')!==String(e.key==='ArrowRight'))arrow.click()
 }
};
$('find').onkeydown=e=>{if(e.key==='Enter')($('tree').querySelector('.row:not(.app) .spacer + button.node')||$('tree').querySelector('.app .node'))?.click()};
$('fold').onclick=()=>{expanded.clear();$('find').value='';$('filter').value='';pref();tree()};
$('star').onclick=()=>{favorites.has(selected)?favorites.delete(selected):favorites.add(selected);select(selected)};
$('refresh').onclick=run(()=>refresh(true));
$('dismiss').onclick=()=>$('dialog').close();
$('edit').onclick=editor;$('groups').onclick=groups;$('settings').onclick=run(settingsDialog);
for(const id of ['folder','ide'])$(id).onclick=run(()=>rpc(id,{id:app.id}));
$('preset').onchange=()=>{drafts.set(selected,{preset:$('preset').value,values:{}});fields()};
$('reset').onclick=()=>{drafts.set(selected,{preset:'',values:{}});$('preset').value='';fields()};
for(const key of ['port','config','build'])$(key).oninput=()=>{
 settings.set(app.id,{manual:true,port:Number($('port').value),config:$('config').value,build:$('build').checked});preview()
};
$('externalStop').onclick=run(async()=>{
 const id=app.id;
 const result=await rpc('request-close',{id,revision:rev});
 notify(result.id+' · остановлено');await syncStatus()
});
for(const action of ['start','restart','stop','open','cancel'])$(action).onclick=run(()=>operate(action));
for(const [id,type] of Object.entries({runLog:'run',buildLog:'build',diagnose:'diagnose'}))$(id).onclick=()=>setLog(type);
for(const [id,source] of [['copy','link'],['copyLog','log']])$(id).onclick=run(async()=>{await navigator.clipboard.writeText($(source).textContent);notify('Скопировано')});
new ResizeObserver(()=>{const tree=$('tree'),a=tree.querySelector('.active');if(a){const diff=a.getBoundingClientRect().bottom-tree.getBoundingClientRect().bottom;if(diff>0)tree.scrollTop+=diff}}).observe($('tree'));
poll();
