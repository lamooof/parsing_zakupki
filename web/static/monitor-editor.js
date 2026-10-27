let searchPresets=[];
function fillSearch(profile){
 $('#keywords').value=profile.keywords.join('\n');$('#depth').value=profile.depth;$('#max-publication-age').value=profile.max_publication_age_days||60;
 $$('input[name="stage"]').forEach(input=>input.checked=profile.stages.includes(input.value));
 $('#date-from').value=profile.publish_date_from||'';$('#date-to').value=profile.publish_date_to||'';
 $('#full').checked=profile.full_cards;$('#documents').checked=profile.documents;
 $('#profile-name').value=profile.name;$('#interval').value=profile.interval_minutes;$('#notification-mode').value=profile.notification_mode;
 $('#webhook-url').value=profile.webhook_url||'';$('#telegram-chat').value=profile.telegram_chat_id||'';$('#telegram-token').value='';
 $('#monitor').checked=true;$('#monitor').onchange({target:$('#monitor')});
}
function cancelMonitorEdit(){editingMonitorID=null;$('#monitor').disabled=false;$('#cancel-edit').hidden=true;$('#search-form-title').textContent='Новый поиск';$('#submit-label').textContent=$('#monitor').checked?'Создать мониторинг':'Запустить поиск';$('#telegram-token').placeholder='123456:ABC…'}
function editMonitor(profile){
 if(!profile)return;cancelMonitorEdit();fillSearch(profile);editingMonitorID=profile.id;
 $('#monitor').disabled=true;$('#search-preset').value='';$('#preset-description').textContent='Изменения применятся к сохранённому мониторингу.';
 $('#search-form-title').textContent='Настройки мониторинга';$('#submit-label').textContent='Сохранить изменения';$('#cancel-edit').hidden=false;
 if(profile.telegram_configured)$('#telegram-token').placeholder='Оставьте пустым, чтобы сохранить токен';
 location.hash='search';$('#profile-name').focus({preventScroll:true});
}
function refreshMonitorFilter(items){
 const select=$('#monitor-filter'),current=select.value;
 select.innerHTML='<option value="">Все мониторинги</option>'+items.map(p=>`<option value="${p.id}">${esc(p.name)}</option>`).join('');
 if(items.some(p=>String(p.id)===current))select.value=current;
}
$('#cancel-edit').onclick=cancelMonitorEdit;
$('#monitor-filter').onchange=()=>{tenderPage=1;load()};
window.addEventListener('monitorsloaded',event=>refreshMonitorFilter(event.detail));
refreshMonitorFilter(monitorProfiles);
$('#search-preset').onchange=event=>{
 const preset=searchPresets.find(p=>p.id===event.target.value);if(!preset)return;
 cancelMonitorEdit();fillSearch(preset);$('#preset-description').textContent=preset.description;
};
async function loadQueue(){try{const data=await json('/api/runs?limit=200');const queued=data.items.filter(r=>r.status==='queued').length,running=data.items.filter(r=>r.status==='running').length;$('#queue-status').textContent=queued||running?`Выполняется: ${running} · в очереди: ${queued}. Поиски обрабатываются последовательно.`:'Очередь свободна. Мониторинги запускаются по расписанию.'}catch(err){$('#queue-status').textContent=err.message}}
(async()=>{try{const data=await json('/search-presets.json');searchPresets=data.items;$('#search-preset').innerHTML+='<option disabled>Подготовленные направления</option>'+data.items.map(p=>`<option value="${esc(p.id)}">${esc(p.name)}</option>`).join('')}catch(err){$('#preset-description').textContent=err.message}})();
loadQueue();setInterval(()=>{loadMonitors();loadQueue();if(!$('#tenders').hidden)load()},30000);
