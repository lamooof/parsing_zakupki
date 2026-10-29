(async()=>{
 const form=$('#retention-form'),button=$('#save-retention'),result=$('#retention-result');
 const render=v=>{
  $('#retention-enabled').checked=v.enabled;
  $('#retention-days').value=v.older_than_days;
  result.textContent=v.enabled?`Автоудаление включено · следующий запуск: ${fmtDate(v.next_run_at)}`:'Автоудаление выключено';
 };
 try{
  const me=await json('/api/me');
  if(me.user.role!=='admin')return;
  render(await json('/api/documents/retention'));
  button.disabled=false;
 }catch(err){result.textContent=err.message}
 form.onsubmit=async event=>{
  event.preventDefault();button.disabled=true;
  try{
   render(await post('/api/documents/retention',{enabled:$('#retention-enabled').checked,older_than_days:+$('#retention-days').value},'PUT'));
  }catch(err){result.textContent=err.message}finally{button.disabled=false}
 };
})();
