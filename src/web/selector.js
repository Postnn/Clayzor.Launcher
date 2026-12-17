// Сведения о вызове и ответах остаются в памяти этой вкладки.
const guid=()=>crypto.randomUUID().replaceAll('-','');
const id=x=>Number.isSafeInteger(x)&&x>0&&x<=2147483647;
const validItem=x=>x!==null&&typeof x==='object'&&id(x.value)&&typeof x.label==='string'&&x.label.length<=8192;

export function selectionMode(address,app){
 const url=new URL(address);
 const params=new Map(Array.from(url.searchParams,([k,v])=>[k.toLowerCase(),v]));
 const mode=params.get('return');
 if(!['1','2'].includes(mode))return null;
 const multiple=mode==='2',items=params.get('returnformat')==='items'||app==='Users'&&multiple;
 return {multiple,items,initial:params.get('selectedid')??params.get('selectedids')??params.get('ids')??''}
}

export function accepts(mode,value){
 if(!mode.items&&!mode.multiple)return id(value);
 if(!Array.isArray(value)||value.length>10000||!mode.multiple&&value.length!==1)return false;
 return value.every(mode.items?validItem:id)&&new Set(value.map(x=>mode.items?x.value:x)).size===value.length
}

export function startSelection(tab,address,app,update,{dropFirst=false}={}){
 const url=new URL(address),mode=selectionMode(address,app);
 if(!mode||url.protocol!=='http:'||url.hostname!=='localhost'||url.username||url.password||url.origin===location.origin)
  throw Error('Недопустимый адрес выбора');
 const requestId=guid();
 const origin=url.origin;
 for(const k of [...url.searchParams.keys()])if(['requestid','returnorigin','returnack'].includes(k.toLowerCase()))url.searchParams.delete(k);
 url.searchParams.set('returnOrigin',location.origin);
 url.searchParams.set('requestId',requestId);
 url.searchParams.set('returnAck','1');
 let accepted=null,currentRevision=1,delivered=false,done=false;
 const clean=()=>{
  if(done)return;
  done=true;
  window.removeEventListener('message',receive);
  clearInterval(timer)
 };
 function receive(event){
  const msg=event.data;
  if(done||event.source!==tab||event.origin!==origin||tab.closed||
     msg?.type!=='clay-select-return'||msg.requestId!==requestId||
     !id(msg.revision)||typeof msg.receipt!=='string'||!/^[a-f0-9]{32}$/i.test(msg.receipt))return;
  const ack=decision=>tab.postMessage({type:'clay-select-ack',requestId,revision:msg.revision,receipt:msg.receipt,decision},origin);
  if(msg.revision!==currentRevision){ack('Stale');return}
  if(!accepts(mode,msg.value)){
   if(!accepted)currentRevision++;
   ack('Rejected');update({state:'Неверный формат результата'});return
  }
  let json;
  try{json=JSON.stringify(msg.value)}catch{ack('Rejected');return}
  if(accepted!==null&&accepted!==json){ack('Stale');return}
  if(accepted===null){
   accepted=json;
   update({state:'Выбор получен',value:msg.value});
   if(dropFirst){update({state:'Первое подтверждение пропущено. После тайм-аута повторите выбор.'});return}
  }
  ack('Accepted');delivered=true;update({state:'Подтверждение отправлено'})
 }
 window.addEventListener('message',receive);
 const timer=setInterval(()=>{
  if(!tab.closed)return;
  clean();update({state:delivered?'Принято, окно закрыто':accepted!==null?'Окно закрыто без подтверждения':'Отмена, исходное значение сохранено',closed:true})
 },300);
 update({state:'Ожидание выбора',initial:mode.initial});
 try{tab.location.replace(url.href)}catch(e){clean();throw e}
 return ()=>{clean();if(!tab.closed)tab.close()}
}
