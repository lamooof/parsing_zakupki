let planOffset = 0;
let planRequest = 0;

function planLink(label, value) {
  try {
    const url = new URL(value);
    if (!['http:', 'https:'].includes(url.protocol)) return '';
    return `<a href="${esc(url.href)}" target="_blank" rel="noopener">${esc(label)}</a>`;
  } catch {
    return '';
  }
}

function renderPlan(item) {
  const org = planLink(item.customer || 'Заказчик в ЕИС', item.customer_url) || esc(item.customer || 'Заказчик уточняется');
  const notice = planLink('Извещение опубликовано', item.notice_url);
  const details = [item.inn ? 'ИНН ' + item.inn : '', item.phone, item.email].filter(Boolean).map(esc);
  const period = item.period ? 'Плановый срок: ' + item.period : 'Срок уточняется';
  return `<article class="tender">
    <div class="date">${esc(item.law)}‑ФЗ<small>${esc(item.updated || item.number || '')}</small></div>
    <div>
      <div class="title">${esc(item.title)}</div>
      <div class="meta">${org}${details.length ? ' · ' + details.join(' · ') : ''}</div>
      <div class="meta">${esc(period)} · ${notice || 'Извещение не подтверждено'}</div>
      <div class="meta">${item.matches.map(esc).join(' · ')}</div>
      ${planLink('Источник в ЕИС', item.url)}
    </div>
    <div class="price">${esc(item.amount || '')}</div>
  </article>`;
}

async function loadPlans() {
  const request = ++planRequest;
  const params = new URLSearchParams({profile_id: $('#plan-monitor').value, q: $('#plan-query').value, offset: planOffset});
  try {
    const data = await json('/api/plan-positions?' + params);
    if (request !== planRequest) return;
    $('#plan-list').innerHTML = data.items.length ? data.items.map(renderPlan).join('') :
      '<div class="empty">Подходящих позиций пока нет. Создайте мониторинг планов на вкладке «Поиск».</div>';
    $('#plan-pages').classList.toggle('hidden', !planOffset && !data.has_more);
    $('#plan-prev').disabled = planOffset === 0;
    $('#plan-next').disabled = !data.has_more;
    $('#plan-page').textContent = 'Страница ' + (planOffset / 50 + 1);
  } catch (error) {
    if (request === planRequest) {
      $('#plan-list').innerHTML = '<div class="empty">' + esc(error.message) + '</div>';
      $('#plan-pages').classList.add('hidden');
    }
  }
}

function showPlanMonitor(id) {
  $('#plan-monitor').value = id;
  $('#plan-query').value = '';
  planOffset = 0;
  location.hash = 'plans';
  loadPlans();
}

function updatePlanMonitors(profiles) {
  const select = $('#plan-monitor');
  const selected = select.value;
  const options = profiles.filter(profile => ['plans', 'customers'].includes(profile.source));
  select.replaceChildren(new Option('Все мониторинги', ''));
  for (const profile of options) select.add(new Option(profile.name, profile.id));
  if (options.some(profile => String(profile.id) === selected)) select.value = selected;
  if (!$('#plans').hidden) loadPlans();
}

$('#plan-filters').onsubmit = event => { event.preventDefault(); planOffset = 0; loadPlans(); };
$('#plan-monitor').onchange = () => { planOffset = 0; loadPlans(); };
$('#plan-prev').onclick = () => { planOffset = Math.max(0, planOffset - 50); loadPlans(); };
$('#plan-next').onclick = () => { planOffset += 50; loadPlans(); };
window.addEventListener('workspaceview', event => { if (event.detail === 'plans') loadPlans(); });
window.addEventListener('monitorsloaded', event => updatePlanMonitors(event.detail));
updatePlanMonitors(monitorProfiles);
