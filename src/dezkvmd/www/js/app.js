/*
    app.js — starts the page and shows what the address asks for

      #/                 the overview, and the other pages of the menu
      #/port/<id>        the viewer with a session
      #/settings/<group> one group of the host settings
      #/account          the own account

    A session goes on while a page of the tools or the settings is open over
    it. The other pages end it. Terminals are windows over everything.
*/
import { api, show, toastError } from './util.js';
import { live } from './live.js';
import { account, setAccount, host, ports } from './ports.js';
import { viewer } from './viewer.js';
import { recording } from './capture.js';
import { approvals } from './approvals.js';
import { terminals } from './terminal.js';
import { uploads } from './uploads.js';
import { newMenu } from './menu.js';
import { overviewPage } from './page-overview.js';
import { portsPage } from './page-ports.js';
import { multiPage } from './page-multi.js';
import { sessionsPage } from './page-sessions.js';
import { libraryPage, terminalPage, agentsPage, keysPage, activityPage, accountPage } from './pages.js';
import { healthPage } from './page-health.js';
import { settingsPage } from './page-settings.js';

const byID = id => document.getElementById(id);
const admin = () => account.administration;

const PAGES = {
    '': { page: overviewPage },
    ports: { page: portsPage },
    multi: { page: multiPage },
    sessions: { page: sessionsPage },
    library: { page: libraryPage, over: true, may: () => account.mayAnywhere('power') },
    terminal: { page: terminalPage, over: true, may: () => account.terminal },
    agents: { page: agentsPage, over: true },
    keys: { page: keysPage, over: true },
    health: { page: healthPage, over: true, may: admin },
    activity: { page: activityPage, over: true },
    settings: { page: settingsPage, over: true, may: admin },
    account: { page: accountPage, over: true }
};
const OLD = { host: 'settings' };
let below = ''; // the viewer under a page
let open = null; // name of the open page, null for the viewer

function route() {
    return decodeURIComponent(window.location.hash.replace(/^#\/?/, ''));
}

function go(to) {
    window.location.hash = '#/' + to;
}

function openRoute() {
    let now = route();
    if (now in OLD) { window.location.replace('#/' + OLD[now]); return; }
    let [name, part = ''] = now.split('/');
    const inViewer = name === 'port' && !!part;
    if (!inViewer && (!Object.hasOwn(PAGES, name) || (PAGES[name].may && !PAGES[name].may()))) name = part = '';
    if (inViewer) below = now; else if (!PAGES[name].over) below = '';

    if (below) viewer.open(below.slice(5)); else viewer.close();
    viewer.setCovered(!inViewer);

    const before = open;
    open = inViewer ? null : name;
    if (before !== null && before !== open) {
        show(PAGES[before].el, false);
        PAGES[before].page.setVisible(false);
    }
    show(byID('shell'), !inViewer);
    if (!inViewer) {
        const entry = PAGES[name];
        if (!entry.el) byID('shell').append(entry.el = entry.page.build());
        show(entry.el, true);
        entry.page.setVisible(true, part);
        menu.set(name, entry.page.title, below);
    }
    window.dezSetTheme(inViewer ? 'viewer' : 'page');
    drawTitle();
}

function drawTitle() {
    const port = below && ports.find(below.slice(5));
    const place = open !== null ? PAGES[open].page.title : port ? port.name : '';
    document.title = (approvals.count ? '(' + approvals.count + ') ' : '') + [viewer.pauseText, place, host.name || 'DezKVM'].filter(Boolean).join(' · ') + (host.name ? ' | DezKVM' : '');
}

async function logout() {
    viewer.close();
    try {
        await api('POST', '/api/v1/logout');
        window.location.href = '/login.html';
    } catch (err) { toastError(err); }
}

const menu = newMenu(logout);
const draw = () => { menu.draw(); drawTitle(); };

function applyHost() {
    window.dezThemes(host.page_theme, host.viewer_theme);
    draw();
}

// An admin may have changed what this user can do
function applyAccount() {
    if (open && PAGES[open].may && !PAGES[open].may()) go('');
    draw();
}

async function start() {
    byID('shell').append(menu.bar, menu.shade, menu.el);
    viewer.init(byID('viewer'), go);

    live.on('hello', applyHost);
    live.on('hello', applyAccount);
    live.on('host', applyHost);
    live.on('online', on => show(byID('offlineNotice'), !on));
    ports.onChange(draw);
    terminals.onChange(draw);
    uploads.onChange(draw);
    approvals.onChange = draw;
    viewer.onPause = drawTitle;

    try { setAccount(await api('GET', '/api/v1/account')); } catch (err) { toastError(err); }
    openRoute();
    if (account.terminal) terminals.restore();
    window.addEventListener('hashchange', openRoute);
    live.start();

    // The host frees the port at once. Coming back with the back button of
    // the browser starts the page again.
    window.addEventListener('pagehide', () => viewer.close());
    window.addEventListener('pageshow', e => { if (e.persisted) window.location.reload(); });
    window.addEventListener('beforeunload', e => { if (recording.time || uploads.active) e.preventDefault(); });
}

start();
