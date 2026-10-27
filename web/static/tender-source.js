function renderTenderSource(tender){
 const field=(label,value,placeholder)=>{
  const text=String(value||'').trim();
  if(!text)return `<div class="tender-source-field"><dt>${label}</dt><dd class="source-missing">${placeholder}</dd></div>`;
  const content=text.length<=420?`<p>${esc(text)}</p>`:`<details><summary><span class="source-preview">${esc(text.slice(0,420))}…</span><span class="source-toggle"></span></summary><p>${esc(text)}</p></details>`;
  return `<div class="tender-source-field"><dt>${label}</dt><dd>${content}</dd></div>`;
 };
 const normalize=value=>String(value||'').trim().replace(/\s+/g,' ');
 const description=normalize(tender.object_description),title=normalize(tender.title);
 return `<dl class="tender-source">${description&&description!==title?field('Описание объекта закупки',tender.object_description,''):''}${field('Заказчик',tender.customer,'Пока не получен из ЕИС')}</dl>`;
}
