'use strict';
// Send to HyPlug: HyPlug's address and a code made there, then one button.
let send = {}, sendHealthy = false, sendBusy = false;
const RUN_LABEL = { import: 'Import', score_contacts: 'Sorting contacts', release: 'Making live' };
function renderSend() {
    if (!state.unlocked) return;
    const s = send.state || {};
    $('send-badge').textContent = s.sending ? 'Sending' : send.configured ? 'Ready' : 'Not set up';
    if (document.activeElement !== $('send-address') && !$('send-address').value) $('send-address').value = send.address || '';
    $('send-code').placeholder = send.code || 'hpjx_…';
    $('send-code').required = !send.code;
    const blocked = !healthy || !sendHealthy || sendBusy || busy;
    $('send-save').disabled = blocked || !!s.sending;
    $('send-start').disabled = blocked || !!s.sending || !send.configured || !!state.running || !!state.transferring;
    $('send-start').title = state.running ? 'Pause extraction first' : '';
    $('send-stop').hidden = !s.sending;
    const total = s.totalBytes || 0;
    $('send-progress').hidden = !s.sending || !total;
    $('send-progress').value = total ? Math.min(1, (s.sentBytes || 0) / total) : 0;
    const counts = s.files ? ` ${s.filesDone || 0} of ${s.files} files · ${formatBytes(Math.min(s.sentBytes || 0, total))} of ${formatBytes(total)}${s.skipped ? ` · ${s.skipped} HyPlug had already` : ''}` : '';
    $('send-phase').textContent = s.sending ? `${s.phase || ''}${counts}` : (s.error || s.message || '');
    $('send-phase').className = s.error && !s.sending ? 'warning' : '';
    const run = s.run;
    $('send-run').textContent = run ? `In HyPlug: ${RUN_LABEL[run.action] || run.action} · ${run.status}${run.status === 'running' && run.progress ? ` · ${run.progress}` : ''}${run.error ? ` · ${run.error}` : ''}` : '';
}
async function refreshSend() {
    if (!state.unlocked) return;
    try { send = await (await request('/api/send')).json(); sendHealthy = true; }
    catch (e) { sendHealthy = false; }
    renderSend();
}
async function sendAction(f) {
    if (sendBusy) return;
    sendBusy = true; error(''); renderSend();
    try { await f(); } catch (e) { error(e.message); } finally { sendBusy = false; await refreshSend(); }
}
$('send-settings').addEventListener('submit', e => {
    e.preventDefault();
    sendAction(async () => {
        await request('/api/send/settings', { address: $('send-address').value, code: $('send-code').value });
        $('send-code').value = '';
    });
});
$('send-start').addEventListener('click', () => sendAction(() => request('/api/send/start', {})));
$('send-stop').addEventListener('click', () => sendAction(() => request('/api/send/stop', {})));
setInterval(refreshSend, 1500);
refreshSend();
