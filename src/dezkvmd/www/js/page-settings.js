/*
    page-settings.js — the settings of the host: groups at the left, the open
    one at the right. In a small window the list comes first.

    Fields are saved when they are changed. Backend: settings_handlers.go.
*/
import { h, api, setText, show, toast, toastError, copyText, submitting } from './util.js';
import { icon } from './icons.js';
import { live } from './live.js';
import { host, ports, PORT_STATES, openPortSettings } from './ports.js';
import { newPage, newList, row, fact, facts, moreLink, part, button } from './page.js';
import { duration, addressOf } from './host-stats.js';
import { newUserList } from './host-users.js';
import { newKeyPart, newServerList } from './host-terminal.js';
import { agentAddress, scriptAddress, scriptFiles } from './host-agents.js';
import { newWebhookList } from './host-webhooks.js';
import { openPowerDialog } from './host-power.js';
import { newDeveloperTools } from './host-developer.js';

const SAVED_MS = 2200;

/* ---------------------------------------------------------- the fields */

const pill = h('div', { class: 'st-saved', role: 'status', hidden: true }, icon('check', 14), 'Saved');
let pillTimer = 0;
function saved() {
    show(pill, true);
    clearTimeout(pillTimer);
    pillTimer = setTimeout(() => show(pill, false), SAVED_MS);
}

const saveHost = changes => api('POST', '/api/v1/settings/host', changes);

// One setting: its name and an explanation, and what sets it
function setting(id, name, note, ...control) {
    return h('div', { class: 'st-row' },
        h('div', { class: 'st-name' }, h(id ? 'label' : 'b', id && { for: id }, name), note && h('small', null, note)),
        h('div', { class: 'st-control' }, control));
}

function textField(field, name, note, props) {
    const id = 'st-' + field, error = h('div', { class: 'mt-error', role: 'alert' });
    const input = h('input', { type: 'text', id, autocomplete: 'off', spellcheck: 'false', ...props, onchange: async () => {
        setText(error, '');
        try { await saveHost({ [field]: input.value }); saved(); } catch (err) { setText(error, err.message); }
    } });
    return {
        el: setting(id, name, note, input, error),
        fill() { if (document.activeElement !== input && !error.textContent) input.value = host[field] ?? ''; }
    };
}

function choice(field, name, note, options) {
    const buttons = Object.entries(options).map(([value, text]) => h('button', { value, onclick: async () => {
        try { await saveHost({ [field]: value }); saved(); } catch (err) { toastError(err); }
    } }, text));
    return {
        el: setting('', name, note, h('div', { class: 'v-switch', role: 'group', 'aria-label': name }, buttons)),
        fill() { for (const b of buttons) b.setAttribute('aria-pressed', String(b.value === host[field])); }
    };
}

/* ------------------------------------------------- the port of the host */

const pagePort = () => Number(window.location.port) || (window.location.protocol === 'https:' ? 443 : 80);

// Follows the host to another port. Behind a reverse proxy the page has its
// own port and stays there.
function followPort(before, now) {
    if (before === now || pagePort() !== before) return;
    const url = new URL(window.location.href);
    url.port = String(now);
    toast('The host is on port ' + now + ' now, going there…', '', 5000);
    setTimeout(() => { window.location.href = url.href; }, 1200);
}
let knownPort = 0;
live.on('hello', () => { knownPort = knownPort || host.port; });
live.on('host', () => {
    if (knownPort) followPort(knownPort, host.port);
    knownPort = host.port;
});

// The page moves, so this one asks for a click
function portField() {
    const input = h('input', { type: 'number', id: 'st-port', min: 1, max: 65535, oninput: draw });
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const change = h('button', { class: 'v-btn primary', type: 'submit', hidden: true }, 'Change');
    const form = h('form', { class: 'v-row' }, input, change);
    const note = h('small', null, 'The page moves to the new port by itself.');
    function draw() { show(change, !input.disabled && input.value !== String(host.port)); }
    form.addEventListener('submit', async e => {
        e.preventDefault();
        if (change.hidden) return;
        setText(error, '');
        try { await saveHost({ port: Number(input.value) }); saved(); } catch (err) { setText(error, err.message); }
        draw();
    });
    return {
        el: h('div', { class: 'st-row' }, h('div', { class: 'st-name' }, h('label', { for: 'st-port' }, 'HTTPS port'), note), h('div', { class: 'st-control' }, form, error)),
        fill() {
            if (document.activeElement !== input) input.value = host.port;
            input.disabled = !!host.port_fixed;
            if (host.port_fixed) setText(note, 'Set with the -port option of dezkvmd, so it cannot be changed here.');
            draw();
        }
    };
}

/* ---------------------------------------------------------- the groups */

// build() returns the content, and what to do when the settings change
// (fill), the ports change (draw), or the group is opened (load).

function fields(...list) {
    return { content: list.map(f => f.el), fill() { for (const f of list) f.fill(); } };
}

const COLOURS = { light: 'Light', dark: 'Dark', auto: 'System' };

function network() {
    const cards = newList('No network interface found.');
    const own = fields(
        textField('reverse_proxy', 'Reverse proxy', ['Only for a proxy like ', h('a', { href: 'https://zoraxy.aroz.org', target: '_blank', rel: 'noopener noreferrer' }, 'Zoraxy'), ' in front of DezKVM. It may then use plain HTTP and tell who the visitor is. ' +
            'Several addresses or networks are separated with commas.'], { placeholder: '192.168.0.4' }),
        textField('stun_server', 'STUN server', 'Helps WebRTC to connect through the internet. At home and over a VPN it is not needed.', { placeholder: 'stun.example.com:3478' }));
    return {
        content: [part('Interfaces', cards.el), part('Access from outside', own.content)],
        fill: own.fill,
        async load() {
            const { net } = await api('GET', '/api/v1/host/summary');
            cards.draw((net || []).map(n => row(h('span', { class: 'status-dot ' + (n.up ? 'on' : '') }), n.name + (addressOf(n) ? ' · ' + addressOf(n) : ''),
                [n.up ? 'Connected' : 'Not connected', n.mac, ...(n.addrs || []).filter(a => a.includes(':')).map(a => a.split('/')[0])].filter(Boolean).join(' · '))));
        }
    };
}

function users() {
    const list = newUserList();
    return {
        action: button('Add a user', list.add, 'primary'),
        content: part('', list.el),
        load: list.load
    };
}

function hardware() {
    const units = newList('No port unit found yet. Plug one in, it shows up here by itself.'), encoders = newList('Loading…');
    return {
        content: [
            part('Port units', units.el),
            part('Video encoders for WebRTC', encoders.el, h('p', { class: 'v-note' }, 'Every port can use another one, see the settings in its viewer.')),
            part('Power of the host', h('p', { class: 'v-note' }, 'Both end every KVM session and switch off the USB and HDMI capture. After a shutdown the host has to be ' +
                'powered on again by hand. They ask for your password.'),
            h('div', { class: 'v-buttons' }, button('Restart host', () => openPowerDialog('reboot')), button('Shut down host', () => openPowerDialog('shutdown'), 'danger')))
        ],
        draw() {
            units.draw(ports.all.map(p => row(h('span', { class: 'status-dot ' + PORT_STATES[p.state].dot }), p.name,
                [PORT_STATES[p.state].text, p.firmware && 'firmware ' + p.firmware, p.usb_path && 'USB ' + p.usb_path].filter(Boolean).join(' · '),
                !p.temporary && h('button', { class: 'v-btn small', onclick: () => openPortSettings(p.uuid) }, 'Settings'))));
        },
        async load() {
            encoders.draw((await api('GET', '/api/v1/webrtc/encoders') || []).map(e => row(h('span', { class: 'status-dot ' + (e.available ? 'on' : '') }), e.label,
                [e.available ? 'Available' : 'Not available', e.detail, !e.available && e.hint].filter(Boolean).join(' · '))));
        }
    };
}

function security() {
    const key = newKeyPart(), servers = newServerList();
    return {
        content: [
            part('SSH key of this host', h('p', { class: 'v-note' }, 'Add this line to ', h('code', null, '~/.ssh/authorized_keys'), ' on a server, and the terminal logs in there without a ' +
                'password. This holds for everyone who may use the terminal here. The private half stays on this host and is not part of a backup.'), key.el),
            part('Known servers', servers.el)
        ],
        load: () => Promise.all([key.load(), servers.load()])
    };
}

function integrations() {
    const agents = h('p', { class: 'v-note' }), keys = h('p', { class: 'v-note' }), hooks = newWebhookList();
    const address = (label, text) => h('div', { class: 'v-row' }, h('input', { type: 'text', readonly: true, value: text, 'aria-label': label }),
        button('Copy', () => copyText(text).then(() => toast('Copied', 'success'), toastError)));
    return {
        content: [
            part('AI agents (MCP)', h('p', { class: 'v-note' }, 'Agents such as Claude Code connect to this address with an access token. While there is no token, this is off.'),
                address('MCP address', agentAddress()), agents, moreLink('AI agents and their tokens', 'agents')),
            part('Scripts (REST API)', h('p', { class: 'v-note' }, 'Your own programs use the ports over this address, with an API key.'),
                address('Address of the REST API', scriptAddress()), scriptFiles(), keys, moreLink('API keys', 'keys')),
            part('Webhooks', h('p', { class: 'v-note' }, 'DezKVM calls an address of yours when something happens, for example of Home Assistant or n8n.'),
                hooks.el, h('div', { class: 'v-buttons' }, button('Add a webhook', hooks.add)))
        ],
        async load() {
            const [a, k] = await Promise.all([api('GET', '/api/v1/agents'), api('GET', '/api/v1/api_keys'), hooks.load()]);
            const text = (n, one, many, none) => n ? n + ' ' + (n === 1 ? one : many) : none;
            setText(agents, text(a.length, 'agent has a token.', 'agents have a token.', 'No agent has a token.'));
            setText(keys, text(k.length, 'API key.', 'API keys.', 'There is no API key yet.'));
        }
    };
}

function backup() {
    const file = h('input', { type: 'file', id: 'stFile', accept: '.json,application/json', required: true });
    const password = h('input', { type: 'password', id: 'stPassword', autocomplete: 'current-password', required: true });
    const form = h('form', { class: 'st-form' }, h('label', { for: 'stFile' }, 'File'), file, h('label', { for: 'stPassword' }, 'Your password'), password,
        h('small', null, 'Replaces all settings and users. Everyone has to log in again.'), h('div', { class: 'mt-error', role: 'alert' }),
        h('button', { class: 'v-btn danger', type: 'submit' }, 'Restore'));
    submitting(form, async () => {
        const body = new FormData();
        body.append('password', password.value);
        body.append('file', file.files[0]);
        const samePort = pagePort() === host.port;
        const answer = await api('POST', '/api/v1/settings/restore', body);
        // All logins ended, the login page follows
        const url = new URL('/login.html', window.location.href);
        if (samePort) url.port = String(answer.port);
        window.location.href = url.href;
    });
    return {
        content: [
            part('Download', h('p', { class: 'v-note' }, 'The file holds all settings, the names of the ports, the webhooks and the users with their password hashes. Keep it in a safe place.'),
                h('a', { class: 'v-btn', href: '/api/v1/settings/backup', download: '' }, 'Download backup')),
            part('Restore', form)
        ]
    };
}

function about() {
    const list = Object.fromEntries(Object.entries({ version: 'Version', built: 'Built from', go: 'Go', model: 'Device', os: 'System', kernel: 'Kernel', cpu: 'Processor', uptime: 'Uptime' }).map(([id, name]) => [id, fact(name)]));
    return {
        content: part('', h('div', { class: 'st-about' }, h('img', { src: '/img/logo.svg', alt: '' }), h('div', null, h('b', null, 'DezKVM'), h('small', null, 'KVM over IP for your own rack'))), facts(Object.values(list))),
        async load() {
            const [program, s] = await Promise.all([api('GET', '/api/v1/host/about'), api('GET', '/api/v1/host/summary')]);
            list.version.set(program.date ? new Date(program.date).toLocaleDateString('en-GB', { dateStyle: 'long' }) : '');
            list.built.set(program.commit ? 'commit ' + program.commit.slice(0, 7) + (program.changed === 'true' ? ', with local changes' : '') : 'unknown');
            list.go.set(program.go);
            list.model.set(s.model);
            list.os.set(s.os);
            list.kernel.set([s.kernel && 'Linux ' + s.kernel, s.arch].filter(Boolean).join(' · '));
            list.cpu.set(s.cores + ' cores, ' + s.threads + ' threads');
            list.uptime.set(duration(s.uptime));
        }
    };
}

const GROUPS = {
    general: ['General', 'gear', 'The name of this host and its address.', () => fields(textField('name', 'Host name', 'Shown in the menu, the title of the page and the terminal.', { required: true }), portField())],
    network: ['Network', 'globe', 'How this host is reached.', network],
    appearance: ['Appearance', 'contrast', 'What everyone starts with. They can choose their own at the bottom of the menu and in the toolbar of the viewer. “System” does what their device does.', () => fields(
        choice('page_theme', 'Pages', 'The overview, the settings, the login and all others', COLOURS),
        choice('viewer_theme', 'Viewer', 'The controls around the remote screen', COLOURS))],
    users: ['Users & access', 'people', 'Admins may do everything. Operators only see and use what an admin allows them.', users],
    hardware: ['Hardware', 'chip', 'The port units, video encoders and the power of the host.', hardware],
    security: ['Security', 'shield', 'The SSH terminal and the servers it knows.', security],
    integrations: ['Integrations', 'plug', 'Other programs that use this KVM.', integrations],
    backup: ['Backup', 'archive', 'Save all settings, or bring them back.', backup],
    developer: ['Developer', 'wrench', 'Defaults that suit this board, the factory reset, and tools for port units.', newDeveloperTools],
    about: ['About', 'info', 'What is running here.', about]
};

/* ------------------------------------------------------------ the page */

const built = {}; // group -> { el, fill, draw, load }
let open = '', visible = false, frame = null;

function buildGroup(name) {
    const [title, , text, build] = GROUPS[name];
    const group = build();
    const el = h('div', { class: 'st-group' },
        h('header', null, h('a', { class: 'v-icon-btn st-back', href: '#/settings', title: 'All settings', 'aria-label': 'All settings' }, icon('left', 17)),
            h('div', null, h('h2', null, title), h('p', null, text)), group.action), group.content);
    return { fill() {}, draw() {}, async load() {}, ...group, el };
}

function drawOpen() {
    if (!visible || !built[open]) return;
    built[open].fill();
    built[open].draw();
}

function openGroup(name) {
    const chosen = Object.hasOwn(GROUPS, name);
    // Without a group a wide window shows the first one, a small one the list
    frame.classList.toggle('list', !chosen);
    open = chosen ? name : 'general';
    if (!built[open]) frame.querySelector('.st-detail').insertBefore((built[open] = buildGroup(open)).el, pill);
    for (const [id, group] of Object.entries(built)) show(group.el, id === open);
    for (const a of frame.querySelectorAll('.st-list a')) {
        if (a.hash === '#/settings/' + open) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
    }
    show(pill, false);
    frame.querySelector('.st-detail').scrollTop = 0;
    drawOpen();
    built[open].load().catch(toastError);
}

export const settingsPage = {
    title: 'Settings',
    build() {
        const list = h('nav', { class: 'st-list', 'aria-label': 'Groups of settings' }, Object.entries(GROUPS).map(([id, [title, symbol]]) =>
            h('a', { href: '#/settings/' + id }, icon(symbol, 17), h('span', null, title), icon('right', 14))));
        frame = h('div', { class: 'st' }, list, h('div', { class: 'st-detail' }, pill));
        live.on('hello', drawOpen);
        live.on('host', drawOpen);
        ports.onChange(drawOpen);
        const page = newPage(this.title, null, frame);
        page.body.classList.add('flush', 'framed');
        return page.el;
    },
    setVisible(on, name) {
        visible = on;
        if (on) openGroup(name);
    }
};
