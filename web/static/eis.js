async function refreshEIS() {
  const panel = document.querySelector('#eis-status');
  try {
    const response = await fetch('/api/eis/status', {cache: 'no-store'});
    const state = await response.json();
    const date = state.expires_at?.split('-').reverse().join('.');
    const expires = date ? 'Токен ЕИС до ' + date : 'Срок токена ЕИС не указан';
    const soon = date && Date.parse(state.expires_at + 'T23:59:59+03:00') - Date.now() < 14 * 86400000;
    const progress = state.total ? 'Загружено с ' + state.from.split('-').reverse().join('.') + ' — ' + state.completed + ' из ' + state.total : '';
    const warning = state.error || state.sync_error || (soon ? 'Подготовьте новый токен' : '');
    panel.textContent = [state.code === 'eis_token_missing' ? '' : expires, warning, progress, state.refreshing ? `Обновляются ${state.refreshing}` : ''].filter(Boolean).join(' · ');
    panel.classList.toggle('warning', Boolean(warning));
  } catch {
    panel.textContent = 'Не удалось проверить состояние выгрузки ЕИС';
    panel.classList.add('warning');
  }
}
refreshEIS();
setInterval(refreshEIS, 60000);
