(async()=>{
 const form=$('#retention-form'),button=$('#save-retention'),result=$('#retention-result');
 const render=v=>{
  $('#retention-enabled').checked=v.enabled;
  $('#retention-archived').checked=v.delete_archived;
  $('#retention-days').value=v.older_than_days;
  result.textContent=(v.enabled?`По возрасту: следующий запуск ${fmtDate(v.next_run_at)}`:'По возрасту: выключено')+(v.delete_archived?' · Архив: очистка каждую минуту':' · Архив: очистка выключена');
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
   render(await post('/api/documents/retention',{enabled:$('#retention-enabled').checked,delete_archived:$('#retention-archived').checked,older_than_days:+$('#retention-days').value},'PUT'));
  }catch(err){result.textContent=err.message}finally{button.disabled=false}
 };
})();
