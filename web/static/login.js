const error = new URLSearchParams(location.search).has('error');
document.querySelector('#login-error').hidden = !error;

const next = new URLSearchParams(location.search).get('next') || '';
if(next.startsWith('/oauth/authorize?')) document.querySelector('#login-next').value=next;
