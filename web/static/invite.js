const form=document.querySelector('#invite-form'),error=document.querySelector('#invite-error');
const token=new URLSearchParams(location.search).get('token');
history.replaceState(null,'','/invite');
form.onsubmit=async e=>{e.preventDefault();const button=form.querySelector('button');button.disabled=true;error.hidden=true;try{const body=Object.fromEntries(new FormData(form));body.token=token;const response=await fetch('/invite',{method:'POST',headers:{'Content-Type':'application/json','X-CSRF-Token':body.csrf},body:JSON.stringify(body)});const data=await response.json();if(!response.ok)throw Error(data.error);location.assign('/')}catch(err){error.textContent=err.message;error.hidden=false}finally{button.disabled=false}};
