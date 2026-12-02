// Opt-in real single-node cluster and Chromium check for Message Threads (channel_type = 13).
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const os = require('node:os');
const net = require('node:net');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { chromium } = require(process.env.WK_DEMO_PLAYWRIGHT || 'playwright');

const delay = ms => new Promise(resolve => setTimeout(resolve, ms));

async function until(check, label, ms = 30000) {
    const deadline = Date.now() + ms;
    while (Date.now() < deadline) {
        if (await check()) return;
        await delay(50);
    }
    throw Error(`Timed out: ${label}`);
}

async function port() {
    const server = net.createServer();
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    const result = server.address().port;
    await new Promise(resolve => server.close(resolve));
    return result;
}

async function main() {
    assert(process.env.WK_DEMO_SERVER_BIN, 'Set WK_DEMO_SERVER_BIN to the freshly built server with embedded Demo');
    const artifactsRoot = process.env.WK_DEMO_ARTIFACTS_DIR
        ? path.resolve(process.env.WK_DEMO_ARTIFACTS_DIR)
        : await fs.mkdtemp(path.join(os.tmpdir(), 'wk-demo-thread-'));
    await fs.mkdir(artifactsRoot, { recursive: true });
    const dataRoot = await fs.mkdtemp(path.join(os.tmpdir(), 'wk-demo-thread-srv-'));

    const api = await port(), raft = await port(), ws = await port();
    const base = `http://127.0.0.1:${api}`;
    await fs.writeFile(path.join(dataRoot, 'wukongim.toml'), `
[node]
id = 1
data_dir = "${dataRoot}/data"
[cluster]
id = "demo-thread-validation"
listen_addr = "127.0.0.1:${raft}"
nodes = [{id = 1, addr = "127.0.0.1:${raft}"}]
initial_slot_count = 8
hash_slot_count = 256
slot_replica_n = 1
[api]
listen_addr = "127.0.0.1:${api}"
external_ws_addr = "ws://127.0.0.1:${ws}"
[manager]
listen_addr = "127.0.0.1:0"
[gateway]
token_auth_on = true
listeners = [{name = "ws", network = "websocket", address = "127.0.0.1:${ws}", transport = "gnet", protocol = "wsmux"}]
[log]
level = "warn"
dir = "${dataRoot}/logs"
`);

    const server = spawn(process.env.WK_DEMO_SERVER_BIN, ['-config', path.join(dataRoot, 'wukongim.toml')], {
        cwd: dataRoot,
        env: Object.fromEntries(Object.entries(process.env).filter(([name]) => !name.startsWith('WK_'))),
        stdio: ['ignore', 'pipe', 'pipe'],
    });
    let log = '';
    server.stdout.on('data', data => { log += data; });
    server.stderr.on('data', data => { log += data; });
    const exits = once(server, 'exit');
    let browser;
    const errors = [];
    const checks = [];

    async function post(route, body) {
        const response = await fetch(base + route, {
            method: 'POST',
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify(body),
        });
        const data = await response.json();
        assert.equal(response.status, 200, `${route}: ${JSON.stringify(data)}`);
        return data;
    }

    const payload = text => Buffer.from(JSON.stringify({ type: 1, content: text })).toString('base64');
    const openConv = async (page, channel) => {
        await page.locator('.conversation-item').filter({ has: page.locator('.title', { hasText: channel }) }).click();
    };
    const parentRow = (page, text) => page.locator('.message').filter({ has: page.locator('.text', { hasText: text }) });
    const threadRow = (page, text) => page.locator('.thread-message').filter({ has: page.locator('.text', { hasText: text }) });
    const hasParentText = (page, text) => page.locator('.message-list .text').getByText(text, { exact: true }).waitFor();
    const hasThreadText = (page, text) => page.locator('.thread-message-list .text').getByText(text, { exact: true }).waitFor();

    async function login(page, uid) {
        page.setDefaultTimeout(30000);
        page.on('pageerror', error => errors.push(`${uid}:pageerror:${error.message}`));
        page.on('console', msg => {
            if (msg.type() === 'error') errors.push(`${uid}:console:${msg.text()}`);
        });
        await page.goto(base + '/demo/?lang=en');
        await page.locator('#account-uid').fill(uid);
        await page.locator('#account-token').fill(`${uid}-thread-test`);
        await page.getByRole('button', { name: 'Log in', exact: true }).click();
        await page.locator('[data-testid="connection-status"][data-state="connected"]').waitFor();
    }

    try {
        await until(async () => {
            try { return (await fetch(base + '/route')).ok; } catch { return false; }
        }, 'cluster readiness');

        for (const uid of ['alice', 'bob']) {
            await post('/user/token', { uid, token: `${uid}-thread-test`, device_flag: 1, device_level: 0 });
        }
        await post('/channel/subscriber_add', { channel_id: 'thread-group', channel_type: 2, subscribers: ['alice', 'bob'] });
        await post('/message/send', {
            from_uid: 'alice',
            channel_id: 'thread-group',
            channel_type: 2,
            header: { red_dot: 1 },
            payload: payload('Thread root in group'),
        });
        await post('/message/send', {
            from_uid: 'alice',
            channel_id: 'bob',
            channel_type: 1,
            header: { red_dot: 1 },
            payload: payload('DM root message'),
        });
        await until(async () => (await post('/conversation/list', { uid: 'alice', limit: 200 })).conversations.length >= 2, 'initial directory');

        browser = await chromium.launch({ headless: true });
        const aliceContext = await browser.newContext({ viewport: { width: 1440, height: 900 } });
        const bobContext = await browser.newContext({ viewport: { width: 1440, height: 900 } });
        const alice = await aliceContext.newPage();
        const bob = await bobContext.newPage();
        await login(alice, 'alice');
        await login(bob, 'bob');

        // 1. Group thread reply + live summary without polluting parent timeline
        await openConv(alice, 'thread-group');
        await openConv(bob, 'thread-group');
        await hasParentText(alice, 'Thread root in group');
        await hasParentText(bob, 'Thread root in group');

        await parentRow(bob, 'Thread root in group').getByRole('button', { name: 'Reply', exact: true }).click();
        await bob.locator('.thread-panel').waitFor();
        await bob.locator('.thread-root-card .text').getByText('Thread root in group', { exact: true }).waitFor();

        const bobThreadInput = bob.getByRole('textbox', { name: 'Reply in thread', exact: true });
        await bobThreadInput.fill('First thread reply');
        await bob.getByRole('button', { name: 'Send reply', exact: true }).click();
        await hasThreadText(bob, 'First thread reply');

        // Alice receives summary live while parent timeline remains clean
        await alice.locator('.thread-summary-bar .thread-summary-count').getByText('1 reply', { exact: true }).waitFor();
        await alice.locator('.thread-summary-bar .thread-summary-preview').getByText('bob: First thread reply', { exact: true }).waitFor();
        assert.equal(await alice.locator('.message-list .text').getByText('First thread reply', { exact: true }).count(), 0);
        checks.push('group thread reply and parent summary hydration');

        // 2. Alice opens thread from summary bar, replies, and edits reply live
        await alice.locator('.thread-summary-bar').click();
        await alice.locator('.thread-panel').waitFor();
        await hasThreadText(alice, 'First thread reply');

        const aliceThreadInput = alice.getByRole('textbox', { name: 'Reply in thread', exact: true });
        await aliceThreadInput.fill('Second thread reply');
        await alice.getByRole('button', { name: 'Send reply', exact: true }).click();
        await hasThreadText(alice, 'Second thread reply');
        await hasThreadText(bob, 'Second thread reply');
        await alice.locator('.thread-summary-bar .thread-summary-count').getByText('2 replies', { exact: true }).waitFor();
        await bob.locator('.thread-summary-bar .thread-summary-count').getByText('2 replies', { exact: true }).waitFor();

        // Edit own thread reply
        await threadRow(alice, 'Second thread reply').getByRole('button', { name: 'Edit', exact: true }).click();
        await alice.locator('.thread-panel').getByRole('textbox', { name: 'Editing message', exact: true }).fill('Second thread reply (edited)');
        await alice.locator('.thread-panel').getByRole('button', { name: 'Save changes', exact: true }).click();
        await hasThreadText(alice, 'Second thread reply (edited)');
        await threadRow(alice, 'Second thread reply (edited)').getByText('Edited', { exact: true }).waitFor();
        await hasThreadText(bob, 'Second thread reply (edited)');
        await bob.locator('.thread-summary-bar .thread-summary-preview').getByText('alice: Second thread reply (edited)', { exact: true }).waitFor();
        await alice.screenshot({ path: path.join(artifactsRoot, 'group-thread-desktop.png') });
        checks.push('live group thread reply edit synced to peer and summary');

        // 3. Direct message (DM) thread with Person parent normalization & projection
        await openConv(alice, 'bob');
        await openConv(bob, 'alice');
        await hasParentText(alice, 'DM root message');
        await hasParentText(bob, 'DM root message');

        await parentRow(bob, 'DM root message').getByRole('button', { name: 'Reply', exact: true }).click();
        await bob.locator('.thread-panel').waitFor();
        await bob.getByRole('textbox', { name: 'Reply in thread', exact: true }).fill('DM thread reply');
        await bob.getByRole('button', { name: 'Send reply', exact: true }).click();
        await hasThreadText(bob, 'DM thread reply');

        await alice.locator('.thread-summary-bar .thread-summary-count').getByText('1 reply', { exact: true }).waitFor();
        await alice.locator('.thread-summary-bar').click();
        await hasThreadText(alice, 'DM thread reply');
        await alice.getByRole('textbox', { name: 'Reply in thread', exact: true }).fill('DM reply back');
        await alice.getByRole('button', { name: 'Send reply', exact: true }).click();
        await hasThreadText(alice, 'DM reply back');
        await hasThreadText(bob, 'DM reply back');
        await alice.locator('.thread-summary-bar .thread-summary-count').getByText('2 replies', { exact: true }).waitFor();
        await alice.screenshot({ path: path.join(artifactsRoot, 'dm-thread-desktop.png') });
        checks.push('DM thread projection bidirectional');

        // 4. Zero-conversation invariant in UI and server directory
        for (const page of [alice, bob]) {
            const titles = await page.locator('.conversation-item .title').allInnerTexts();
            assert(titles.every(t => !t.startsWith('t1/')), `UI conversation list must not contain thread channel: ${JSON.stringify(titles)}`);
        }
        for (const uid of ['alice', 'bob']) {
            const convList = await post('/conversation/list', { uid, limit: 200 });
            const badConvs = (convList.conversations || []).filter(c => c.channel_type === 13 || String(c.channel_id || '').startsWith('t1/'));
            assert.equal(badConvs.length, 0, `server /conversation/list for ${uid} leaked thread conversations: ${JSON.stringify(badConvs)}`);
        }
        checks.push('zero-conversation invariant verified in UI and server');

        // 5. Reload persistence via batch /channel/thread/summaries and /channel/messagesync
        await alice.reload();
        await alice.locator('[data-testid="connection-status"][data-state="connected"]').waitFor();
        await openConv(alice, 'thread-group');
        await hasParentText(alice, 'Thread root in group');
        await alice.locator('.thread-summary-bar .thread-summary-count').getByText('2 replies', { exact: true }).waitFor();
        await alice.locator('.thread-summary-bar .thread-summary-preview').getByText('alice: Second thread reply (edited)', { exact: true }).waitFor();
        await alice.locator('.thread-summary-bar').click();
        await hasThreadText(alice, 'First thread reply');
        await hasThreadText(alice, 'Second thread reply (edited)');

        await openConv(alice, 'bob');
        await alice.locator('.thread-summary-bar .thread-summary-count').getByText('2 replies', { exact: true }).waitFor();
        await alice.locator('.thread-summary-bar').click();
        await hasThreadText(alice, 'DM thread reply');
        await hasThreadText(alice, 'DM reply back');
        checks.push('reload batch summary and thread history persistence');

        // 6. Mobile viewport check (390x844)
        await alice.setViewportSize({ width: 390, height: 844 });
        await alice.locator('.thread-panel').waitFor();
        assert(await alice.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'mobile thread panel must not overflow horizontally');
        await alice.screenshot({ path: path.join(artifactsRoot, 'thread-mobile.png') });
        await alice.getByRole('button', { name: 'Close thread', exact: true }).click();
        assert.equal(await alice.locator('.thread-panel').count(), 0);
        checks.push('mobile responsive overlay and close button');

        assert.deepEqual(errors, []);
        const report = { passed: true, artifactsRoot, checks, pageErrors: errors };
        await fs.writeFile(path.join(artifactsRoot, 'report.json'), JSON.stringify(report, null, 2));
        console.log(JSON.stringify(report));
    } catch (error) {
        if (browser) {
            for (const [index, context] of browser.contexts().entries()) {
                for (const page of context.pages()) {
                    await page.screenshot({ path: path.join(artifactsRoot, `failure-${index}.png`) }).catch(() => {});
                }
            }
        }
        console.error('Thread E2E artifacts:', artifactsRoot, 'Server log:', log);
        throw error;
    } finally {
        await browser?.close();
        server.kill('SIGTERM');
        await Promise.race([exits, delay(3000)]);
        if (server.exitCode === null) server.kill('SIGKILL');
        await fs.rm(dataRoot, { recursive: true, force: true }).catch(() => {});
    }
}

main().catch(error => {
    console.error(error);
    process.exit(1);
});
