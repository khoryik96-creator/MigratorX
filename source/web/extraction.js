'use strict';
let downloadPlanKey = '';
let extraction = {}, extractionHealthy = false, uploadBusy = false;
const readable = text => (text || '').replaceAll('_', ' ');
const formatBytes = bytes => bytes < 1024 ? `${bytes} B` : bytes < 1048576 ? `${(bytes/1024).toFixed(1)} KB` : bytes >= 1073741824 ? `${(bytes / 1073741824).toFixed(1)} GB` : `${(bytes / 1048576).toFixed(1)} MB`;
const kindNeeds = {contacts:['companies'], jobs:['companies'], placements:['jobs','companies']};
const kindBoxes = [...document.querySelectorAll('input[name="kind"]')];
const tickedKinds = () => kindBoxes.filter(box => box.checked).map(box => box.value);
let shownKinds = '';
// Shows what the saved extraction was last started with, once: ticks changed
// since then stay as the person left them.
function showKinds(summary) {
    const key = summary.id ? `${summary.id}:${(summary.kinds || []).join()}` : '';
    if (key === shownKinds) return;
    shownKinds = key;
    for (const box of kindBoxes) box.checked = !summary.kinds || summary.kinds.includes(box.value);
}
for (const box of kindBoxes) box.addEventListener('change', () => {
    for (const other of kindBoxes) {
        if (box.checked && kindNeeds[box.value]?.includes(other.value)) other.checked = true;
        if (!box.checked && kindNeeds[other.value]?.includes(box.value)) other.checked = false;
    }
});
// How fast it goes, from what the page saw saved over the last ten minutes.
let pace = [];
function timeLeft(summary) {
    if (!state.running || state.mode !== 'extraction') { pace = []; return ''; }
    const now = Date.now();
    if (pace.at(-1)?.done !== summary.collected) pace.push({at:now, done:summary.collected || 0});
    pace = pace.filter(p => now - p.at < 600000);
    if (!pace.length) return ''; // nothing new for ten minutes: waiting for JobAdder
    const first = pace[0], minutes = (now - first.at) / 60000, done = (summary.collected || 0) - first.done;
    if (minutes < 1 || done < 20) return '';
    const perMinute = done / minutes, left = (summary.pending || 0) / perMinute;
    const time = left < 90 ? `${Math.max(1, Math.round(left))} minutes` : `${Math.round(left / 60)} hours`;
    return `About ${Math.round(perMinute).toLocaleString()} requests a minute; what is known now takes roughly ${time} more. `;
}
let wasRunning = false;
function renderExtraction() {
    // The counts shown are from during the run: get the final ones at once.
    if (wasRunning && !state.running) setTimeout(refreshExtraction, 0);
    wasRunning = Boolean(state.running);
    const summary = extraction.summary || {};
    const blocked = !healthy || !extractionHealthy || state.running || state.connecting || state.transferring || busy || uploadBusy || coolingDown();
    $('extract-pause').hidden = !state.running || state.mode !== 'extraction';
    const pilot = Boolean(summary.pilotCandidateIds?.length);
    const legacy = Boolean(summary.id) && summary.integrityVersion !== 2;
    document.body.classList.toggle('pilot-mode', Boolean(state.pilotMode || pilot));
    $('extract-title').textContent = state.pilotMode || pilot ? 'Candidate migration pilot' : 'Extract records & files';
    if (state.pilotMode && !summary.id) $('pilot-setup').open = true;
    $('legacy-extraction').hidden = !legacy;
    $('extract-start').disabled = blocked || !state.connected || pilot || legacy;
    $('pilot-start').disabled = blocked || !state.connected || !state.verifiedAgency || Boolean(summary.id);
    $('pilot-setup').hidden = Boolean(summary.id);
    showKinds(summary);
    $('extract-kinds').hidden = pilot || legacy;
    $('extract-kinds').disabled = blocked;
    $('kinds-waiting').hidden = !summary.parked;
    $('kinds-waiting').textContent = `${(summary.parked || 0).toLocaleString()} known requests are set aside because their type is not ticked.`;
    $('extract-start').textContent = summary.id ? 'Start over from the beginning' : 'Start extraction';
    $('extract-start').classList.toggle('primary', !summary.id);
    $('extract-resume').classList.toggle('primary', Boolean(summary.id));
    $('pilot-connect-first').hidden = !state.connected || !!state.verifiedAgency;
    $('source-submit').disabled = blocked || pilot;
    $('extract-resume').disabled = blocked || !state.connected || !summary.id || legacy;
    $('extract-catch-up').hidden = !summary.id || pilot || legacy;
    $('extract-catch-up').disabled = blocked || !state.connected;
    $('catch-up-note').hidden = $('extract-catch-up').hidden;
    $('catch-up-note').textContent = 'Catch up reads the lists again and saves only records and files that are new or changed since.' + (summary.round ? ` Last one started ${new Date(summary.roundStartedAt).toLocaleString()}: ${summary.added.toLocaleString()} new and ${summary.changed.toLocaleString()} changed records.` : '');
    $('prepare-downloads').disabled = blocked;
    $('export-folder').hidden = !window.showDirectoryPicker;
    $('export-folder').disabled = blocked;
    $('download-manifest').disabled = blocked;
    $('download-part').disabled = blocked;
    $('extraction-status').textContent = (pilot ? 'Pilot · ' : '') + (readable(summary.status === 'running' && !state.running ? 'paused' : summary.status) || 'Not started');
    const metrics = [['Source IDs indexed', summary.records], ['Native files saved', summary.files], ['Requests saved', summary.collected], ['Known pending', summary.pending], ['Unresolved requests', summary.gaps]];
    $('extraction-metrics').replaceChildren(...metrics.map(([label, value]) => {const card = node('div', ''); card.append(node('strong', (value || 0).toLocaleString()), node('span', label));return card;}));
    $('extraction-current').textContent = (state.mode === 'extraction' ? (state.running ? `${state.current}… ` : `${state.message || ''} `) : '') + timeLeft(summary) + (summary.id ? `${formatBytes(summary.bytes || 0)} saved · ${summary.tasks?.toLocaleString() || 0} known requests${summary.covered ? ` · ${summary.covered.toLocaleString()} not asked again, the lists had them` : ''} · completeness unverified${extraction.unlinkedObjects ? ` · ${extraction.unlinkedObjects} unlinked objects need review` : ''}` : 'Extract full source records, notes, linked data and retained native files.');
    $('scope-summary').textContent = '· completeness unverified';
    $('scope-results').replaceChildren(...(extraction.scope || []).map(area => {const tr = document.createElement('tr');tr.title = area.required;tr.append(node('td', area.area), node('td', area.collected.toLocaleString()), node('td', area.gaps.toLocaleString()), node('td', readable(area.status)));return tr;}));
    $('route-results').replaceChildren(...(extraction.routes || []).map(route => {const tr = document.createElement('tr');tr.append(node('td', route.path), node('td', `${route.collected} / ${route.requests}`), node('td', String(route.gaps)), node('td', route.equivalent ? `Bulk source: ${route.equivalent}` : route.policy));return tr;}));
    $('extraction-limits').replaceChildren(...(extraction.limitations || []).map(text => node('li', text)));
    $('source-results').replaceChildren(...(extraction.imports || []).map(source => {const row = node('div', '');row.className = 'source-result';row.append(node('strong', source.name), node('span', `${readable(source.status)} · ${source.records.toLocaleString()} indexed rows${source.missingIdentityRows ? ` · ${source.missingIdentityRows.toLocaleString()} missing source IDs` : ''} · ${formatBytes(source.blob.bytes)}`), node('small', source.message));return row;}));
}
async function refreshExtraction() {
    if (!state.unlocked) return;
    try {extraction = await (await request('/api/extraction')).json();extractionHealthy = true;}
    catch (e) {extractionHealthy = false;error(`${e.message} Extraction results may be stale.`);}
    renderExtraction();
}
$('pilot-form').addEventListener('submit', event => {
    event.preventDefault();
    const pilotCandidateIds = $('pilot-ids').value.trim().split(/[\s,]+/).filter(Boolean);
    action(async () => {
        $('extraction-downloads').hidden = true;
        await request('/api/extract', {pilotCandidateIds});
        await refreshExtraction();
    });
});
$('extract-start').addEventListener('click', () => {
    if (extraction.summary?.id && !confirm('Start over and download everything ticked again? To continue, or to get more types, press Cancel and use Resume.')) return;
    action(async () => {$('extraction-downloads').hidden = true;await request('/api/extract', {resume:false,kinds:tickedKinds()});await refreshExtraction();});
});
$('extract-resume').addEventListener('click', () => action(async () => {$('extraction-downloads').hidden = true;await request('/api/extract', {resume:true,...(extraction.summary?.pilotCandidateIds?.length ? {} : {kinds:tickedKinds()})});await refreshExtraction();}));
$('extract-catch-up').addEventListener('click', () => action(async () => {$('extraction-downloads').hidden = true;await request('/api/extract', {resume:true,catchUp:true,kinds:tickedKinds()});await refreshExtraction();}));
$('source-upload').addEventListener('submit', e => {
    e.preventDefault();
    if (uploadBusy) return;
    const file = $('source-file').files[0]; if (!file) return;
    const query = new URLSearchParams({name:file.name, entity:$('source-entity').value, idField:$('source-id-field').value, source:$('source-kind').value});
    uploadBusy = true; renderExtraction(); error('');
    const xhr = new XMLHttpRequest(); xhr.open('POST', `/api/sources?${query}`);xhr.setRequestHeader('X-Migration-Session',session);xhr.setRequestHeader('Content-Type','application/octet-stream');
    xhr.upload.onprogress = event => {$('upload-progress').textContent = event.lengthComputable ? `${Math.round(event.loaded/event.total*100)}% uploaded · preserving and indexing…` : 'Preserving and indexing…';};
    xhr.onload = async () => {uploadBusy = false;if (xhr.status !== 201) {try {error(JSON.parse(xhr.responseText).error || 'Intake failed.');} catch {error('Intake failed.');}} else {$('source-file').value = '';$('extraction-downloads').hidden = true;}$('upload-progress').textContent = '';await refresh();await refreshExtraction();};
    xhr.onerror = () => {uploadBusy = false;$('upload-progress').textContent = '';error('Upload interrupted. Check the intake list before retrying.');renderExtraction();};
    xhr.send(file);
});
$('prepare-downloads').addEventListener('click', () => action(async () => {
    const plan = await (await request('/api/downloads')).json();downloadPlanKey = plan.plan;
    $('object-part').replaceChildren(...plan.parts.map((part,index) => {const option = node('option', `Part ${index+1} · ${part.files} objects · ${formatBytes(part.bytes)}`);option.value=String(index);return option;}));
    $('download-part').hidden = !plan.parts.length;$('object-part').hidden = !plan.parts.length;$('extraction-downloads').hidden = false;
}));
async function nativeDownload(manifest) {
    await action(async () => {const ticket = await (await request('/api/download-ticket', {manifest,part:Number($('object-part').value || 0),plan:downloadPlanKey})).json();const anchor = document.createElement('a');anchor.href=ticket.url;anchor.download='';anchor.click();});
}
$('download-manifest').addEventListener('click', () => nativeDownload(true));
$('download-part').addEventListener('click', () => nativeDownload(false));
setInterval(refreshExtraction, 8000);
setTimeout(refreshExtraction, 1000);

$('extract-pause').addEventListener('click', () => action(async () => {await request('/api/pause',{});await refreshExtraction();}));

const ledgerName = 'hyplug-download-progress.json';

async function savedFile(directory, name) {
    try { return await (await directory.getFileHandle(name)).getFile(); }
    catch (e) { if (e.name !== 'NotFoundError') throw e; return null; }
}

async function writeSaved(directory, name, data) {
    const output = await (await directory.getFileHandle(name,{create:true})).createWritable();
    try {
        if (typeof data === 'string') { await output.write(data); await output.close(); }
        else await data.pipeTo(output);
    } catch (e) { try { await output.abort(); } catch {} throw e; }
}

async function verifySaved(directory, name, entry) {
    if (!entry || !/^[a-f0-9]{64}$/.test(entry.sha256)) return false;
    const file = await savedFile(directory,name);
    if (!file || file.size !== entry.size) return false;
    const res = await fetch('/api/verify-saved-zip', {
        method:'POST',
        headers:{'X-Migration-Session':session,'X-HyPlug-Zip-SHA256':entry.sha256},
        body:file,
    });
    if (!res.ok) throw new Error('Could not check a saved ZIP. Keep this folder and try again.');
    return (await res.json()).verified;
}

$('export-folder').addEventListener('click', () => action(async () => {
    const parent = await window.showDirectoryPicker({mode:'readwrite'});
    const plan = await (await request('/api/downloads')).json();
    const folder = await parent.getDirectoryHandle(`JobAdder-export-${plan.plan.slice(0,24)}`,{create:true});
    const progress = $('folder-progress');
    const completed = Object.create(null);
    const saved = await savedFile(folder,ledgerName);
    if (saved && saved.size <= 4 * 1024 * 1024) {
        try {
            const previous = JSON.parse(await saved.text());
            if (previous?.plan === plan.plan && previous.completed) Object.assign(completed,previous.completed);
        } catch (e) { if (!(e instanceof SyntaxError)) throw e; }
    }
    const bytes = plan.parts.reduce((sum,entry) => sum + entry.bytes,0);
    $('folder-estimate').textContent = `Source files: ${formatBytes(bytes)}. Leave room for the ZIPs and manifest.`;
    const names = ['jobadder-extraction-manifest.zip',...plan.parts.map(part=>`jobadder-objects-${part.first}-${part.last}.zip`)];
    let reused = 0;
    try {
        for (const [i,name] of names.entries()) {
            progress.textContent = `Checking ZIP ${i+1} of ${names.length}…`;
            if (await verifySaved(folder,name,completed[name])) { reused++; continue; }
            if (Number.isFinite(plan.stagingAvailableBytes) && plan.stagingAvailableBytes < plan.stagingRequiredBytes) {
                throw new Error(`The temporary drive needs about ${formatBytes(plan.stagingRequiredBytes)} free. Free space and resume.`);
            }
            const ticket = await (await request('/api/download-ticket',{manifest:i===0,part:Math.max(0,i-1),plan:plan.plan})).json();
            const res = await fetch(ticket.url,{cache:'no-store'});
            if (!res.ok || !res.body) throw new Error('The ZIP could not be downloaded.');
            const sha256 = res.headers.get('X-HyPlug-Zip-SHA256');
            const size = Number(res.headers.get('Content-Length'));
            if (!/^[a-f0-9]{64}$/.test(sha256 || '') || !Number.isSafeInteger(size) || size <= 0) {
                throw new Error('The ZIP response has no verification information.');
            }
            progress.textContent = `Saving ZIP ${i+1} of ${names.length}…`;
            await writeSaved(folder,name,res.body);
            if ((await savedFile(folder,name))?.size !== size) throw new Error('The saved ZIP has the wrong size.');
            completed[name] = {sha256,size};
            await writeSaved(folder,ledgerName,JSON.stringify({plan:plan.plan,completed}));
        }
    } catch (e) { progress.textContent = 'Export incomplete. Choose the same parent folder to resume.'; throw e; }
    progress.textContent = reused ? `Export saved. Reused ${reused} verified ZIP ${reused === 1 ? 'file' : 'files'}.` : 'Export saved. Keep the folder private.';
}));
