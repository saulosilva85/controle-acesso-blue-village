package pareamento

// SetupPage é a tela em que o computador da portaria informa o servidor.
// Chama bvConnect(endereço) e bvConfirm(); recebe bvStart(endereço,msg), fail(msg) e askCode(código).
const SetupPage = `<!doctype html><html lang="pt-BR"><meta charset="utf-8"><style>
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#0f1b2d;color:#e6eefb;font:16px 'Segoe UI',sans-serif}
main{width:380px;background:#1c2739;border:1px solid #2f3d55;border-radius:12px;padding:32px;text-align:center}
h1{color:#4aa3f5;font-size:22px;margin:0 0 6px}p{color:#aab8d0;margin:10px 0}
label{display:block;text-align:left;font-size:13px;font-weight:600;margin:18px 0 6px}
input{width:100%;box-sizing:border-box;padding:11px;border-radius:8px;border:1px solid #2f3d55;background:#0f172a;color:#fff;font-size:16px}
button{width:100%;margin-top:18px;padding:12px;border:0;border-radius:8px;background:#1565e0;color:#fff;font-weight:600;font-size:15px;cursor:pointer}
button:disabled{opacity:.6}.code{font:700 22px Consolas,monospace;color:#fff;letter-spacing:1px}#msg{color:#ff8a80}.hide{display:none}
</style><main><h1>Blue Village Residence</h1><p>Conectar este computador ao servidor</p>
<form id="f"><label for="a">IP do computador servidor</label><input id="a" placeholder="Ex.: 192.168.0.10" autocomplete="off" autofocus required>
<button id="go">Conectar</button></form>
<div id="c" class="hide"><p>Confira se este código é igual ao mostrado no servidor, no menu <b>Equipamentos</b>:</p><p class="code" id="code"></p>
<p>Ao continuar, o Windows pode perguntar se deseja instalar o certificado. Responda <b>Sim</b>.</p>
<button id="ok">O código é igual, continuar</button><button id="back" type="button">Voltar</button></div>
<p id="msg"></p></main><script>
const $=id=>document.getElementById(id);
function form(){$('f').classList.remove('hide');$('c').classList.add('hide');$('go').disabled=false;$('go').textContent='Conectar'}
function fail(m){form();$('msg').textContent=m}
function askCode(code){$('f').classList.add('hide');$('c').classList.remove('hide');$('msg').textContent='';$('code').textContent=code;$('ok').disabled=false}
function bvStart(address,message){$('a').value=address;$('msg').textContent=message}
$('f').onsubmit=e=>{e.preventDefault();$('msg').textContent='';$('go').disabled=true;$('go').textContent='Conectando...';bvConnect($('a').value)};
$('ok').onclick=()=>{$('ok').disabled=true;bvConfirm()};
$('back').onclick=form;
</script></html>`
