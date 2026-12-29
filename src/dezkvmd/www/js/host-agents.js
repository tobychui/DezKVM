/*
    host-agents.js — the access tokens of AI agents and the API keys of
    scripts: the lists, the dialog for a new one, and how the common programs
    use it. See mod/agents and mod/automation.
*/
import { h, api, show, setText, copyText, confirmBox, openModal, toast, toastError } from './util.js';
import { newPermissionTable, permissionText } from './permissions.js';
import { account, ports } from './ports.js';
import { icon } from './icons.js';
import { newList, row } from './page.js';

const NAME = 'dezkvm'; // of the server in the settings of the agent

/* -------------------------------------------------- how to use a token */

export const agentAddress = () => window.location.origin + '/mcp';
export const scriptAddress = () => window.location.origin + '/api/automation/v1';

const AGENT_PROGRAMS = {
    'Claude Code': [
        'Run this command:',
        secret => 'claude mcp add --transport http ' + NAME + ' ' + agentAddress() + ' --header "Authorization: Bearer ' + secret + '"'
    ],
    Hermes: [
        'Add this to ~/.hermes/config.yaml, then enter /reload mcp:',
        secret => 'mcp_servers:\n  ' + NAME + ':\n    url: "' + agentAddress() + '"\n    headers:\n      Authorization: "Bearer ' + secret + '"'
    ],
    'LM Studio': [
        'Add this to mcp.json (Program tab, Install, Edit mcp.json):',
        secret => JSON.stringify({ mcpServers: { [NAME]: { url: agentAddress(), headers: { Authorization: 'Bearer ' + secret } } } }, null, 2)
    ],
    Others: [
        'MCP over Streamable HTTP, with this address and header:',
        secret => agentAddress() + '\nAuthorization: Bearer ' + secret
    ]
};

// pin recognizes the certificate that DezKVM made itself
const curl = (program, next, secret, pin) => [program, pin && '-k --pinnedpubkey "' + pin + '"', '-H "Authorization: Bearer ' + secret + '"', scriptAddress() + '/ports']
    .filter(Boolean).join(next);
const SCRIPT_PROGRAMS = {
    Python: [
        'Save dezkvm.py next to your script. It needs nothing else:',
        (secret, pin) => 'from dezkvm import DezKVM\n\nkvm = DezKVM(\n    "' + window.location.origin + '",\n    "' + secret + '"' + (pin ? ',\n    pin="' + pin + '"' : '') + ')\n' +
            'for port in kvm.ports():\n    print(port.name, port.info["power_light"])\n    port.screenshot(port.name + ".jpg")'
    ],
    'curl on Linux or macOS': ['Lists the ports:', (secret, pin) => curl('curl', ' \\\n  ', secret, pin)],
    'curl on Windows': ['Lists the ports, in PowerShell:', (secret, pin) => curl('curl.exe', ' `\n  ', secret, pin)],
    Others: [
        'Send this header with every request:',
        (secret, pin) => scriptAddress() + '\nAuthorization: Bearer ' + secret + (pin ? '\n\nPublic key of the certificate: ' + pin : '')
    ]
};

const fileLink = (name, text, save) => h('a', { href: '/api/automation/v1/' + name, target: '_blank', download: save && name }, text);
export const scriptFiles = () => h('p', { class: 'v-note ag-files' }, fileLink('API.md', 'Reference with examples'), ' · ', fileLink('openapi.json', 'OpenAPI file', true), ' · ', fileLink('dezkvm.py', 'Python library', true));

// What differs between the two
const AGENTS = {
    path: '/api/v1/agents', symbol: 'robot', programs: AGENT_PROGRAMS, programLabel: 'Connect it with',
    add: 'Add an agent', placeholder: 'Claude on my laptop', make: 'Make the token', secret: 'Access token',
    note: () => window.location.protocol === 'https:' && h('small', null, 'Most agents refuse the self-signed certificate of this host. ' +
        'Use the address of your reverse proxy then, if this is not it already.'),
    asks: true
};
const SCRIPTS = {
    path: '/api/v1/api_keys', symbol: 'key', programs: SCRIPT_PROGRAMS, programLabel: 'Use it with',
    add: 'Add an API key', placeholder: 'Nightly backup', make: 'Make the key', secret: 'API key',
    note: scriptFiles,
    asks: false
};

const copy = text => copyText(text).then(() => toast('Copied', 'success'), toastError);

function showSecret(kind, name, secret, pin) {
    const field = h('input', { type: 'text', readonly: true, value: secret, 'aria-label': kind.secret, onfocus: () => field.select() });
    const program = h('select', { id: 'agProgram' }, Object.keys(kind.programs).map(p => h('option', null, p)));
    const how = h('small'), code = h('pre', { class: 'ag-code' });
    const draw = () => {
        const [text, example] = kind.programs[program.value];
        setText(how, text);
        setText(code, example(secret, pin));
    };
    program.addEventListener('change', draw);
    draw();
    const box = h('div', { class: 'ui small modal', role: 'dialog', 'aria-label': kind.secret },
        h('div', { class: 'header' }, kind.secret + ' for ' + name),
        h('div', { class: 'content hs-form' },
            h('p', null, 'Copy it now, it is not shown again. Whoever has it can do what you allowed, so treat it like a password.'),
            h('div', { class: 'ag-secret' }, field, h('button', { class: 'ui basic button', type: 'button', onclick: () => copy(secret) }, 'Copy')),
            h('label', { class: 'mt-field-label', for: 'agProgram' }, kind.programLabel), program, how, code,
            h('button', { class: 'ui basic button', type: 'button', onclick: () => copy(code.textContent) }, 'Copy this'),
            kind.note()),
        h('div', { class: 'actions' }, h('button', { class: 'ui primary button approve' }, 'Done')));
    openModal(box, { closable: false, onHidden: () => setTimeout(() => box.remove()) });
}

/* ----------------------------------------------------------- new token */

function addToken(kind, done) {
    const name = h('input', { type: 'text', id: 'agName', autocomplete: 'off', maxlength: 64, placeholder: kind.placeholder });
    const noApproval = h('input', { type: 'checkbox', id: 'agNoApproval' });
    const approval = h('div', { hidden: true },
        h('div', { class: 'ui checkbox' }, noApproval, h('label', { for: 'agNoApproval' }, 'Do not ask before it uses "Power and disks"')),
        h('small', null, 'Otherwise a person has to allow every press of a power button and every image in this page.'));
    const table = newPermissionTable({}, account.may, () => show(approval, kind.asks && table.uses('power')));
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const send = h('button', { class: 'ui primary button', type: 'submit' }, kind.make);
    let made = null;
    const box = h('form', { class: 'ui small modal', role: 'dialog', 'aria-label': kind.add },
        h('div', { class: 'header' }, kind.add),
        h('div', { class: 'content hs-form' },
            h('label', { class: 'mt-field-label', for: 'agName' }, 'Name'), name,
            h('div', { class: 'mt-field-label' }, 'What it may do'), table.el, approval,
            !kind.asks && h('small', null, 'Nobody is asked before a script uses "Power and disks", so give that only to scripts you trust.'), error),
        h('div', { class: 'actions' }, h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'), send));
    box.addEventListener('submit', async e => {
        e.preventDefault();
        setText(error, '');
        send.classList.add('loading');
        try {
            made = await api('POST', kind.path, {
                name: name.value, ports: table.value(), no_approval: noApproval.checked && table.uses('power')
            });
            window.jQuery(box).modal('hide');
        } catch (err) { setText(error, err.message); }
        send.classList.remove('loading');
    });
    openModal(box, { onHidden: () => {
        setTimeout(() => {
            box.remove();
            if (made) { showSecret(kind, name.value.trim(), made.secret, made.pin); done(); }
        });
    } });
}

/* ------------------------------------------------------------ the list */

const date = time => new Date(time).toLocaleString('en-GB', { dateStyle: 'medium', timeStyle: 'short' });

// wanted(token) picks the ones to show. An admin gets those of all users.
export const newAgentList = wanted => newTokenList(AGENTS, wanted);
export const newKeyList = wanted => newTokenList(SCRIPTS, wanted);

function newTokenList(kind, wanted) {
    const list = newList('None yet.');
    let tokens = [];
    const draw = () => list.draw(tokens.map(tokenRow));
    async function load() {
        try { tokens = (await api('GET', kind.path)).filter(wanted); draw(); } catch (err) { toastError(err); }
    }
    ports.onChange(uuid => { if (!uuid && tokens.length) draw(); }); // for the names
    async function remove(token) {
        if (!await confirmBox({
            title: 'Remove ' + token.name + '?', action: 'Remove', danger: true,
            text: (kind.asks ? 'Its access token' : 'The key') + ' stops working at once, also in the middle of something.'
        })) return;
        try { await api('DELETE', kind.path + '/' + token.id); } catch (err) { toastError(err); }
        load();
    }
    const tokenRow = token => row(icon(kind.symbol), token.name, [
        permissionText(token.ports),
        token.user !== account.id && 'belongs to ' + token.owner,
        token.last_used ? 'last used ' + date(token.last_used) : 'never used',
        kind.asks && token.no_approval && 'does not ask before it uses power and disks'
    ].filter(Boolean).join(' · '),
    h('button', { class: 'v-btn small', type: 'button', onclick: () => remove(token) }, 'Remove'));
    return { el: list.el, load, add: () => addToken(kind, load) };
}
