const error = new URLSearchParams(location.search).has('error');
document.querySelector('#login-error').hidden = !error;
