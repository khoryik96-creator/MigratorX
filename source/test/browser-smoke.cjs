// Synthetic-only UI check. No JobAdder or HyPlug credentials are used.
const { chromium, expect } = require(process.env.HP_PLAYWRIGHT_PACKAGE || '../../../web/node_modules/@playwright/test');
const { spawn } = require('node:child_process');
const fs = require('node:fs/promises');
const path = require('node:path');
const os = require('node:os');
const net = require('node:net');
const binary = path.resolve(process.argv[2] || 'dist/HiringPlugMigration');
const screenshots = process.argv[3] && path.resolve(process.argv[3]);
async function port() { return new Promise(resolve => { const s = net.createServer(); s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => resolve(p)); }); }); }
async function start(demo, pilotMode = false) {
    const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'hp-discovery-smoke-'));
    const p = await port();
    const proc = spawn(binary, ['--workspace', dir, '--port', String(p), '--no-browser', ...(demo ? ['--demo'] : []), ...(pilotMode ? ['--pilot'] : [])], { stdio: 'ignore' });
    let startupError;
    proc.on('error', () => { startupError = true; });
    const exited = new Promise(resolve => proc.once('close', resolve));
    async function close() {
        let forced = false;
        if (proc.exitCode === null && !startupError) {
            proc.kill('SIGINT');
            await Promise.race([exited, new Promise(resolve => setTimeout(resolve, 3000))]);
            if (proc.exitCode === null) {
                forced = true;
                proc.kill('SIGKILL');
                await exited;
            }
        }
        await fs.rm(dir, { recursive: true, force: true });
        if(forced) throw Error('Discovery tool did not stop cleanly');
    }
    const file = path.join(dir, ...(demo ? ['demo'] : []), 'HyPlug Migration.url');
    for (let i = 0; i < 100 && !startupError && proc.exitCode === null; i++) {
        try {
            const url = (await fs.readFile(file, 'utf8')).split('URL=')[1].trim();
            return { url, close };
        } catch {
            await new Promise(resolve => setTimeout(resolve, 100));
        }
    }
    await close();
    throw Error('Local discovery tool did not start');
}
(async () => {
    let demo, real, pilot, browser;
    try {
        if (screenshots)
            await fs.mkdir(screenshots, { recursive: true });
        demo = await start(true);
        real = await start(false);
        browser = await chromium.launch({ ...(process.env.HP_E2E_CHROMIUM ? { executablePath: process.env.HP_E2E_CHROMIUM } : {}), args: ['--no-sandbox'] });
        const page = await browser.newPage({ viewport: { width: 1280, height: 1000 } }), errors = [];
        page.on('pageerror', e => errors.push(e.message));
        await page.goto(demo.url);
        await expect(page.getByText('DEMO · Synthetic sample counts. No JobAdder account is connected.', { exact: true })).toBeVisible();
        await page.getByRole('button', { name: 'Start new inventory', exact: true }).click();
        await expect(page.getByRole('button', { name: 'Pause', exact: true })).toBeVisible();
        await page.getByRole('button', { name: 'Pause', exact: true }).click();
        await expect(page.getByText('Paused. Completed checkpoints are saved.', { exact: true })).toBeVisible();
        await page.getByRole('button', { name: 'Resume / retry unresolved', exact: true }).click();
        await expect(page.getByText('Inventory finished. Review all coverage gaps before planning a full export.', { exact: true })).toBeVisible({ timeout: 30000 });
        const candidates = page.getByRole('row').filter({ has: page.getByRole('cell', { name: 'Candidates', exact: true }) });
        await expect(candidates).toContainText('80,000');
        const payroll = page.getByRole('row').filter({ has: page.getByRole('cell', { name: 'Candidate payroll/billing', exact: true }) });
        await expect(payroll).toContainText('Requires candidate-level discovery');
        await expect(payroll).toContainText('Unknown');
        const denied = page.getByRole('row').filter({ has: page.getByRole('cell', { name: 'Opportunities', exact: true }) });
        await expect(denied).toContainText('Unknown');
        await expect(denied).toContainText('Permission denied');
        const download = page.waitForEvent('download');
        await page.getByRole('button', { name: 'Download count report', exact: true }).click();
        const reportFile = await (await download).path();
        const report = JSON.parse(await fs.readFile(reportFile, 'utf8'));
        if (!report.demo || report.report.status !== 'finished')
            throw Error('Demo report context missing');
        const zipDownload = page.waitForEvent('download');
        await page.getByRole('button', { name: 'Download original responses', exact: true }).click();
        if ((await zipDownload).suggestedFilename() !== 'jobadder-original-responses.zip')
            throw Error('Original response export unavailable');
        // Companies only first; the rest is set aside, then fetched on Resume.
        const kind = name => page.locator(`input[name="kind"][value="${name}"]`);
        for (const name of ['companies','candidates','notes','files','other']) await kind(name).uncheck();
        for (const name of ['contacts','jobs','placements']) await expect(kind(name)).not.toBeChecked();
        await page.getByRole('button', {name:'Start extraction',exact:true}).click();
        await expect(page.locator('#error')).toContainText('Tick at least one kind of record');
        await kind('contacts').check();
        await expect(kind('companies')).toBeChecked();
        await kind('contacts').uncheck();
        if (screenshots) await page.locator('#extraction-section').screenshot({path:path.join(screenshots,'pick-types.png')});
        await page.getByRole('button', {name:'Start extraction',exact:true}).click();
        await expect(page.locator('#extraction-status')).toHaveText('api pass finished',{timeout:45000});
        await expect(page.locator('#extraction-current')).toContainText('Finished what you ticked');
        await expect(page.locator('#kinds-waiting')).toContainText('set aside');
        await expect(page.locator('#extraction-metrics strong').nth(1)).toHaveText('0');
        await expect(kind('candidates')).not.toBeChecked();
        if (screenshots) await page.locator('#extraction-section').screenshot({path:path.join(screenshots,'types-finished.png')});
        for (const name of ['placements','candidates','notes','files','other']) await kind(name).check();
        await kind('contacts').check();
        await page.getByRole('button', {name:'Resume extraction / retry gaps',exact:true}).click();
        await page.getByRole('button', {name:'Pause extraction',exact:true}).click();
        await expect(page.locator('#extraction-status')).toHaveText('paused',{timeout:15000});
        await page.getByRole('button', {name:'Resume extraction / retry gaps',exact:true}).click();
        await expect(page.locator('#extraction-status')).toHaveText('api pass finished',{timeout:45000});
        await expect(page.locator('#extraction-metrics')).toContainText('Native files saved');
        const metricValues = await page.locator('#extraction-metrics strong').allTextContents();
        if(Number(metricValues[1].replaceAll(',','')) < 2) throw Error('Native file extraction missing');
        // Nothing changed in the synthetic account: catching up saves nothing.
        const saved = await page.locator('#extraction-metrics strong').nth(1).textContent();
        await page.getByRole('button', {name:'Catch up with JobAdder',exact:true}).click();
        await expect(page.locator('#extraction-current')).toContainText('Caught up: 0 new and 0 changed',{timeout:45000});
        await expect(page.locator('#extraction-status')).toHaveText('api pass finished',{timeout:4000});
        await expect(page.locator('#catch-up-note')).toContainText('0 new and 0 changed records');
        await expect(page.locator('#extraction-metrics strong').nth(1)).toHaveText(saved);
        if (screenshots) await page.locator('#extraction-section').screenshot({path:path.join(screenshots,'caught-up.png')});
        await expect(page.locator('#scope-results tr')).toHaveCount(30);
        await expect(page.locator('#route-results tr')).toHaveCount(240);
        await page.getByRole('button', {name:'Prepare downloads',exact:true}).click();
        const manifestDownload=page.waitForEvent('download');
        await page.getByRole('button', {name:'Download manifest & indexes',exact:true}).click();
        if((await manifestDownload).suggestedFilename()!=='jobadder-extraction-manifest.zip') throw Error('Extraction manifest missing');
        await expect(page.getByRole('button', {name:'Download selected part',exact:true})).toBeEnabled({timeout:10000});
        const objectsDownload=page.waitForEvent('download');
        await page.getByRole('button', {name:'Download selected part',exact:true}).click();
        if(!(await objectsDownload).suggestedFilename().startsWith('jobadder-objects-')) throw Error('Extraction objects missing');
        await expect(page.getByRole('button', {name:'Preserve & index file',exact:true})).toBeEnabled({timeout:10000});
        await page.locator('#source-file').setInputFiles({name:'synthetic-candidates.csv',mimeType:'text/csv',buffer:Buffer.from('candidateId,name\n7,Synthetic Person\n')});
        await page.locator('#source-entity').selectOption('candidates');
        await page.getByRole('button', {name:'Preserve & index file',exact:true}).click();
        await expect(page.locator('#source-results')).toContainText('indexed unverified');
        await page.locator('#source-file').setInputFiles({name:'synthetic-account.bak',mimeType:'application/octet-stream',buffer:Buffer.from('synthetic opaque backup')});
        await page.getByRole('button', {name:'Preserve & index file',exact:true}).click();
        await expect(page.locator('#source-results')).toContainText('needs adapter');
        // Use real HTTP with an in-browser folder double and fail one write.
        await page.evaluate(() => {
            window.__files = new Map();
            window.__failExport = true;
            window.showDirectoryPicker = async () => ({getDirectoryHandle: async () => ({
                async getFileHandle(name, options) {
                    if (!options?.create && !window.__files.has(name)) throw new DOMException('Missing', 'NotFoundError');
                    return {getFile: async () => window.__files.get(name), createWritable: async () => {
                        const chunks = [];
                        const stream = new WritableStream({
                            write(chunk) {
                                if (window.__failExport && name.startsWith('jobadder-objects-')) {
                                    window.__failExport = false;
                                    throw new Error('Interrupted write');
                                }
                                chunks.push(chunk);
                            },
                            close() { window.__files.set(name, new File(chunks,name)); },
                        });
                        stream.write = async chunk => {
                            const writer = stream.getWriter();
                            try { await writer.write(chunk); } finally { writer.releaseLock(); }
                        };
                        stream.close = async () => {
                            const writer = stream.getWriter();
                            try { await writer.close(); } finally { writer.releaseLock(); }
                        };
                        return stream;
                    }};
                },
            })});
        });
        const folder = page.getByRole('button',{name:'Save or resume export to folder',exact:true});
        await folder.click();
        await expect(page.locator('#folder-progress')).toContainText('Export incomplete.');
        await folder.click();
        await expect(page.locator('#folder-progress')).toContainText('Reused 1 verified ZIP file.');
        if (screenshots) await page.screenshot({path:path.join(screenshots,'full-extraction.png'),fullPage:true});
        if (screenshots)
            await page.screenshot({ path: path.join(screenshots, 'discovery-demo.png'), fullPage: true });
        await page.setViewportSize({ width: 390, height: 900 });
        if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth))
            throw Error('Mobile layout overflows');
        if (screenshots)
            await page.screenshot({ path: path.join(screenshots, 'discovery-mobile.png'), fullPage: true });
        await page.route('**/api/status', route => route.fulfill({
            status: 503,
            json: {error: 'Workspace progress could not be read.'}
        }));
        await expect(page.getByRole('alert')).toContainText('Workspace progress could not be read.');
        await expect(candidates).toContainText('80,000');
        await expect(page.getByRole('button', {name:'Start new inventory',exact:true})).toBeDisabled();
        await expect(page.getByRole('button', {name:'Download original responses',exact:true})).toBeDisabled();
        if(screenshots) await page.screenshot({path:path.join(screenshots,'workspace-read-error.png'),fullPage:true});
        await page.unroute('**/api/status');
        await expect(page.getByRole('button', {name:'Start new inventory',exact:true})).toBeEnabled();
        await expect(page.getByRole('alert')).toBeHidden();
        await page.route('**/api/status', async route => {
            const original=await route.fetch();
            const data=await original.json();
            data.retryAt=new Date(Date.now()+15*60*1000).toISOString();
            await route.fulfill({response:original,json:data});
        });
        await expect(page.getByText(/^Waiting until /)).toBeVisible();
        await expect(page.getByRole('button', {name:'Resume / retry unresolved',exact:true})).toBeDisabled();
        if(screenshots) await page.screenshot({path:path.join(screenshots,'provider-cooldown.png'),fullPage:true});
        await page.unroute('**/api/status');
        await expect(page.getByRole('button', {name:'Resume / retry unresolved',exact:true})).toBeEnabled();
        // A slow download must not disable the rest of the same browser UI.
        let releaseArchive;
        const heldArchive = new Promise(resolve => { releaseArchive = resolve; });
        await page.route('**/api/originals.zip', async route => {
            await heldArchive;
            await route.continue();
        });
        const archiveRequest = page.waitForRequest('**/api/originals.zip');
        await page.getByRole('button', {name:'Download original responses',exact:true}).click();
        await archiveRequest;
        await expect(page.getByRole('button', {name:'Start new inventory',exact:true})).toBeEnabled();
        const resumedDownload = page.waitForEvent('download');
        releaseArchive();
        await resumedDownload;
        await page.unroute('**/api/originals.zip');
        // A fresh run can briefly have no checkpoints. Do not leave the old
        // run's candidate counts visible while that empty status is displayed.
        await page.route('**/api/status', async route => {
            const original = await route.fetch();
            const data = await original.json();
            data.report.results = [];
            await route.fulfill({ response: original, json: data });
        });
        await expect(page.getByText('Start an inventory to check account coverage.', { exact: true })).toBeVisible();
        await expect(candidates).toHaveCount(0);
        await page.unroute('**/api/status');
        await page.setViewportSize({ width: 1280, height: 1000 });
        await page.goto(real.url);
        await expect(page.getByRole('heading', { name: 'Open your private workspace', exact: true })).toBeVisible();
        if (screenshots)
            await page.screenshot({ path: path.join(screenshots, 'workspace-unlock.png'), fullPage: true });
        await page.getByLabel('Workspace passphrase', { exact: true }).fill('Synthetic browser workspace only');
        await page.getByRole('button', { name: 'Unlock workspace', exact: true }).click();
        await expect(page.getByRole('heading', { name: '1 · Connect JobAdder', exact: true })).toBeVisible();
        await expect(page.getByRole('button', { name: 'Start new inventory', exact: true })).toBeDisabled();
        if (screenshots)
            await page.screenshot({ path: path.join(screenshots, 'jobadder-connect.png'), fullPage: true });
        await page.route('**/api/status',async route => {
            const original=await route.fetch();const data=await original.json();
            data.connectionError='Token exchange: JobAdder rejected the app credentials. Recopy the Client ID and current Client Secret from the same JobAdder application (HTTP 400).';
            await route.fulfill({response:original,json:data});
        });
        await expect(page.locator('#connection-error')).toBeVisible();
        await expect(page.locator('#connection-error')).toContainText('Token exchange:');
        await expect(page.locator('#connection-state')).toHaveText('Not connected');
        await page.locator('#connection-error').scrollIntoViewIfNeeded();
        if(screenshots) await page.screenshot({path:path.join(screenshots,'jobadder-connection-error.png'),fullPage:true});
        await page.unroute('**/api/status');
        await expect(page.locator('#connection-error')).toBeHidden();
        pilot = await start(true,true);
        await page.goto(pilot.url);
        await expect(page.getByRole('heading',{name:'Candidate migration pilot'})).toBeVisible();
        await page.getByLabel('JobAdder candidate IDs').fill('https://au3.jobadder.com/candidates/7?tab=4');
        await expect(page.getByRole('button', {name:'Extract selected candidates',exact:true})).toBeEnabled();
        if (screenshots) {
            await page.locator('#pilot-setup').scrollIntoViewIfNeeded();
            await page.screenshot({path:path.join(screenshots, 'pilot-setup.png')});
        }
        await page.getByRole('button', {name:'Extract selected candidates',exact:true}).click();
        await expect(page.locator('#extraction-status')).toHaveText('Pilot · api pass finished',{timeout:25000});
        await expect(page.locator('#extraction-metrics strong')).toHaveText(['3','2','6','0','0']);
        await expect(page.locator('#extract-start')).toBeHidden();
        await page.getByRole('button',{name:'Prepare downloads',exact:true}).click();
        const bundleDir = screenshots && path.join(screenshots,'synthetic-pilot-bundle');
        if (bundleDir) await fs.mkdir(bundleDir,{recursive:true});
        for (const button of ['Download manifest & indexes', 'Download selected part']) {
            const event = page.waitForEvent('download');
            await page.getByRole('button',{name:button,exact:true}).click();
            const download = await event;
            if (bundleDir) await download.saveAs(path.join(bundleDir,download.suggestedFilename()));
        }
        await page.setViewportSize({width:390,height:900});
        await page.locator('#extraction-section').scrollIntoViewIfNeeded();
        if (await page.evaluate(() => document.documentElement.scrollWidth > innerWidth))
            throw Error('Mobile pilot layout overflows');
        if (screenshots) await page.screenshot({path:path.join(screenshots, 'pilot-results-mobile.png')});
        if (errors.length)
            throw Error('UI runtime error');
        console.log('UI passed: bounded pilot export, full extraction, native files, 30-area/240-route coverage, provider CSV/opaque intake, native downloads, private workspace, demo inventory, pause/resume, denied-access reporting, downloads, storage errors, cooldown, clean shutdown and mobile layout.');
    }
    finally {
        await browser?.close();
        const cleanup = await Promise.allSettled([demo?.close(), real?.close(), pilot?.close()]);
        for(const result of cleanup) if(result.status === 'rejected') throw result.reason;
    }
})().catch(e => { console.error(String(e.message).replace(/#[a-f0-9]{64}/g, '#[redacted]')); process.exit(1); });
