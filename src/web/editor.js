// Изменения остаются в персональном черновике вкладки до подтверждения.
export function editRegistry({original,base,root,rpc,done,close,selected,el}){
 const encode=v=>JSON.stringify(v,null,2);
 const warn=el('span','muted','Изменения запишутся в общий launcher.json после проверки.');
 warn.id='editNote';warn.setAttribute('role','status');
 const button=(name,fn,cls='')=>{
  const b=el('button',cls,name);
  b.onclick=async()=>{try{await fn()}catch(err){warn.className='danger';warn.textContent=err.message}}
  return b
 };
 let draft=structuredClone(original),current,raw=false;
 const panel=el('div','editpanel'),actions=el('div','actions');
 const list=el('select');list.setAttribute('aria-label','Запись');
 const body=el('div','editbody');
 const whole=el('textarea');whole.spellcheck=false;whole.setAttribute('aria-label','Конфигурация JSON');
 function enumerate(){
  const nodes=[];
  function visit(arr,parent,kind,depth){
   for(const node of arr){
    const row={node,arr,parent,kind,depth};
    nodes.push(row);
    if(node.forms)visit(node.forms,row,'form',depth+1);
    if(node.children)visit(node.children,row,'form',depth+1);
    if(node.parameters)visit(node.parameters,row,'param',depth+1);
    if(node.presets)visit(node.presets,row,'preset',depth+1)
   }
  }
  visit(draft.apps,null,'app',0);
  visit(draft.groups,null,'group',0);
  return nodes
 }
 const kind=x=>x.node.children?'Папка':({app:'Приложение',form:'Форма',param:'Поле',preset:'Сценарий',group:'Группа'})[x.kind];
 const caption=x=>kind(x)+' · '+(x.node.title||x.node.label||x.node.id||x.node.key||'Новая запись');
 let commit=()=>{};
 function render(target){
  const nodes=enumerate();current=nodes.find(x=>x.node===target)||nodes[0];
  list.replaceChildren(...nodes.map((x,i)=>new Option('　'.repeat(x.depth)+caption(x),i)));
  list.value=String(nodes.indexOf(current));
  list.onchange=()=>{try{commit();render(nodes[Number(list.value)]?.node)}catch(e){warn.textContent=e.message;list.value=String(nodes.indexOf(current))}};
  body.replaceChildren();const edits=[];
  commit=()=>edits.forEach(fn=>fn());
  const tools=el('div','tools');
  body.append(tools);
  function add(name,arr,init){
   tools.append(button('+ '+name,async()=>{
    commit();
    const item=await init();
    arr().push(item);render(item)
   }))
  }
  add('Приложение',()=>draft.apps,async()=>({id:'',title:'',project:'',port:(await rpc('candidate')).port,forms:[],configuration:'Debug'}));
  add('Группа запуска',()=>draft.groups,()=>({id:'',title:'',apps:[]}));
  if(!current)return;
  const {node,arr,parent}=current,children=node.forms||node.children;
  if(children){
   add('Папка',()=>children,()=>({id:'',title:'',children:[]}));
   add('Форма',()=>children,()=>({id:'',title:'',path:'/'}))
  }else if(node.path){
   add('Поле',()=>node.parameters??=[],()=>({key:'',label:'',description:'',type:'string'}));
   add('Сценарий',()=>node.presets??=[],()=>({id:'',title:'',values:{}}))
  }
  if(parent)tools.append(button('К родителю',()=>{commit();render(parent.node)}));
  const fields=el('div','editfields');body.append(fields);
  function field(key,title,style='text',required=false){
   const label=el('label','',title);
   const item=style==='json'?el('textarea'):el('input');
   if(style!=='json')item.type=style;
   if(style==='checkbox')item.checked=!!node[key];
   else item.value=style==='json'?encode(node[key])??'':node[key]??'';
   item.setAttribute('aria-label',title);
   label.append(item);fields.append(label);
   if(style==='json')label.className='wide';
   edits.push(()=>{
    if(item.value===''&&!required){delete node[key];return}
    if(style==='checkbox'){node[key]=item.checked;return}
    if(style==='number'){node[key]=Number(item.value);return}
    if(style==='json'){
     try{node[key]=JSON.parse(item.value)}catch{throw Error('Проверьте JSON в поле «'+title+'»')}
    }else node[key]=item.value.trim()
   })
  }
  if(current.kind==='param'){
   field('key','Ключ');field('label','Подпись');field('type','Тип');field('description','Описание');
   field('in','Расположение (path или query)');field('required','Обязательное','checkbox');
   field('min','Минимум','number');field('max','Максимум','number');field('default','По умолчанию (JSON)','json');field('options','Варианты (JSON)','json')
  }else{field('id','ID');field('title','Название')}
  if(node.forms){
   field('project','Путь к .csproj');field('port','Порт','number',true);field('profile','Профиль');field('configuration','Конфигурация');
   field('readyPath','Путь проверки');field('home','ID главной формы');
   field('instanceDirs','Дополнительные папки проекта или сборки (массив JSON)','json');field('dependencies','Зависимости (JSON)','json');field('uriBindings','Привязки URI (JSON)','json')
  }else if(current.kind==='group')field('apps','ID приложений (JSON)','json',true);
  else if(current.kind==='preset')field('values','Значения полей (JSON)','json',true);
  else if(node.path!=null){field('path','Маршрут');field('selector','Выбор (single или both)');field('aliases','Алиасы (JSON)','json')}
  const moves=el('div','tools');body.append(moves);
  for(const [text,delta] of [['↑ Выше',-1],['↓ Ниже',1]]){
   const b=button(text,()=>{commit();const i=arr.indexOf(node);arr.splice(i,1);arr.splice(i+delta,0,node);render(node)});
   b.disabled=!arr[arr.indexOf(node)+delta];moves.append(b)
  }
  if(current.kind==='form'){
   const dest=el('select');dest.setAttribute('aria-label','Переместить в');
   dest.add(new Option('Переместить в…',''));
   for(const [i,n] of nodes.entries()){
    if(!n.node.forms&&!n.node.children||n===parent)continue;
    let above=n;while(above&&above!==current)above=above.parent;
    if(!above)dest.add(new Option(caption(n),i))
   }
   dest.onchange=()=>{if(dest.value==='')return;try{commit();const to=nodes[Number(dest.value)].node;arr.splice(arr.indexOf(node),1);(to.forms||to.children).push(node);render(node)}catch(e){warn.textContent=e.message}};
   moves.append(dest)
  }
  moves.append(button('Удалить запись',()=>{
   if(!confirm('Убрать «'+caption(current)+'» из реестра вместе с вложенными записями? Файлы проекта сохранятся.'))return;
   arr.splice(arr.indexOf(node),1);render(parent?.node)
  },'danger'))
 }
 function review(text){
  let summary=[];
  function compare(a,b,name){
   if(a===b)return;
   if(a&&b&&typeof a==='object'&&typeof b==='object'){
    for(const k of new Set([...Object.keys(a),...Object.keys(b)]))compare(a[k],b[k],name+'.'+k)
   }else summary.push(name+'   '+(JSON.stringify(a)??'—')+' → '+(JSON.stringify(b)??'—'))
  }
  compare(original,JSON.parse(text),'реестр');
  if(!summary.length)throw Error('Изменений нет');
  const diff=el('pre','',summary.join('\n'));
  const buttons=el('div','actions');
  const save=button('Сохранить реестр',async()=>{
   save.disabled=true;
   try{await rpc('save',{revision:base,text});close();await done()}finally{save.disabled=false}
  },'primary');
  buttons.append(button('Назад',()=>root.replaceChildren(panel,warn,actions)),save);
  root.replaceChildren(el('strong','','Проверьте изменения'),diff,warn,buttons)
 }
 const toggle=button('JSON',async()=>{
  if(!raw){commit();whole.value=encode(draft);panel.replaceChildren(whole);toggle.textContent='Дерево'}
  else{await rpc('validate',{revision:base,text:whole.value});draft=JSON.parse(whole.value);panel.replaceChildren(list,body);render();toggle.textContent='JSON'}
  raw=!raw
 });
 const verify=button('Проверить и сохранить',async()=>{
  if(!raw)commit();
  const text=raw?whole.value:encode(draft);
  await rpc('validate',{revision:base,text});review(text)
 },'primary');
 actions.append(toggle,button('Отмена',close),verify);
 panel.append(list,body);root.append(panel,warn,actions);
 render(enumerate().find(x=>x.node.id===selected)?.node)
}
