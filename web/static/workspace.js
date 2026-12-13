(()=>{
 const tabs=[...document.querySelectorAll('[role="tab"]')];
 const ids=tabs.map(tab=>tab.getAttribute('aria-controls'));
 let saved;try{saved=localStorage.getItem('tender_active_view')}catch{}
 function show(id,push=false){
  if(!ids.includes(id))id='monitors';
  tabs.forEach(tab=>{const active=tab.getAttribute('aria-controls')===id;tab.setAttribute('aria-selected',String(active));tab.tabIndex=active?0:-1});
  ids.forEach(key=>document.getElementById(key).hidden=key!==id);
  try{localStorage.setItem('tender_active_view',id)}catch{}
  if(push)history.pushState(null,'','#'+id);
  window.dispatchEvent(new CustomEvent('workspaceview', {detail:id}));
  window.scrollTo({top:0,behavior:'instant'});
 }
 tabs.forEach(tab=>tab.addEventListener('click',event=>{event.preventDefault();show(tab.getAttribute('aria-controls'),true)}));
 document.querySelector('[role="tablist"]').addEventListener('keydown',event=>{
  if(!['ArrowLeft','ArrowRight','Home','End'].includes(event.key))return;
  event.preventDefault();let index=tabs.indexOf(document.activeElement);
  index=event.key==='Home'?0:event.key==='End'?tabs.length-1:(index+(event.key==='ArrowRight'?1:-1)+tabs.length)%tabs.length;
  tabs[index].focus();show(ids[index],true);
 });
 window.addEventListener('hashchange',()=>show(location.hash.slice(1)));
 window.addEventListener('popstate',()=>show(location.hash.slice(1)));
 show(location.hash.slice(1)||saved||'monitors');
})();
