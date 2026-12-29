/*
    host-webhooks.js — the addresses that DezKVM calls when something happens:
    the list and the dialogs for a new one. See mod/automation/webhooks.go.
*/
import { h, api, show, setText, copyText, confirmBox, openModal, toast, toastError } from './util.js';
import { ports } from './ports.js';
import { icon } from './icons.js';
import { newList, row } from './page.js';

// type -> [text, chosen at first]
const EVENTS = {
    power_on: ['A computer was switched on', true],
    power_off: ['A computer was switched off', true],
    job_started: ['A copy or an image write starts', false],
    job_ended: ['A copy or an image write ended', true],
    port: ['Anything else about a port changed', false],
    port_removed: ['A port was removed', false]
};
const SHORT = { power_on: 'switched on', power_off: 'switched off', job_started: 'job starts', job_ended: 'job ended', port: 'any change', port_removed: 'port removed', test: 'test' };

const copy = text => copyText(text).then(() => toast('Copied', 'success'), toastError);
const tick = (id, text, checked, onchange) => {
    const box = h('input', { type: 'checkbox', id, checked, onchange });
    return { box, el: h('div', { class: 'ui checkbox tick' }, box, h('label', { for: id }, text)) };
};

function showSecret(name, secret) {
    const field = h('input', { type: 'text', readonly: true, value: secret, 'aria-label': 'Secret', onfocus: () => field.select() });
    const box = h('div', { class: 'ui small modal', role: 'dialog', 'aria-label': 'Secret' },
        h('div', { class: 'header' }, 'Secret for ' + name),
        h('div', { class: 'content hs-form' },
            h('p', null, 'With this secret the other side can check that a request comes from DezKVM: the header X-DezKVM-Signature has the HMAC-SHA256 ' +
                'of the body. You only need it for that. It is not shown again.'),
            h('div', { class: 'ag-secret' }, field, h('button', { class: 'ui basic button', type: 'button', onclick: () => copy(secret) }, 'Copy'))),
        h('div', { class: 'actions' }, h('button', { class: 'ui primary button approve' }, 'Done')));
    openModal(box, { closable: false, onHidden: () => setTimeout(() => box.remove()) });
}

function addWebhook(done) {
    const name = h('input', { type: 'text', id: 'whName', autocomplete: 'off', maxlength: 60, placeholder: 'Home Assistant' });
    const url = h('input', { type: 'text', inputmode: 'url', id: 'whURL', autocomplete: 'off', spellcheck: 'false', placeholder: 'http://192.168.0.5:8123/api/webhook/...' });
    const events = Object.entries(EVENTS).map(([type, [text, first]]) => ({ type, ...tick('whEvent-' + type, text, first) }));
    const some = h('div', { class: 'wh-ports', hidden: true });
    const all = tick('whAll', 'All ports, also those that are added later', true, () => show(some, !all.box.checked));
    const chosen = ports.all.map(p => ({ id: p.uuid, ...tick('whPort-' + p.uuid, p.name, false) }));
    some.append(...chosen.map(c => c.el));
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const send = h('button', { class: 'ui primary button', type: 'submit' }, 'Add');
    let made = null;
    const box = h('form', { class: 'ui small modal', role: 'dialog', 'aria-label': 'Add a webhook', novalidate: true },
        h('div', { class: 'header' }, 'Add a webhook'),
        h('div', { class: 'content hs-form' },
            h('label', { class: 'mt-field-label', for: 'whName' }, 'Name'), name,
            h('label', { class: 'mt-field-label', for: 'whURL' }, 'Address'), url,
            h('div', { class: 'mt-field-label' }, 'Call it when'), events.map(e => e.el),
            h('small', null, 'On and off are read from the power light, so its cable has to be connected to the KVM.'),
            h('div', { class: 'mt-field-label' }, 'For'), all.el, some, error),
        h('div', { class: 'actions' }, h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'), send));
    box.addEventListener('submit', async e => {
        e.preventDefault();
        setText(error, '');
        const only = chosen.filter(c => c.box.checked).map(c => c.id);
        if (!all.box.checked && !only.length) { setText(error, 'Choose at least one port.'); return; }
        send.classList.add('loading');
        try {
            made = await api('POST', '/api/v1/webhooks', {
                name: name.value, url: url.value, events: events.filter(x => x.box.checked).map(x => x.type), ports: all.box.checked ? [] : only
            });
            window.jQuery(box).modal('hide');
        } catch (err) { setText(error, err.message); }
        send.classList.remove('loading');
    });
    openModal(box, { onHidden: () => {
        setTimeout(() => {
            box.remove();
            if (made) { showSecret(made.name, made.secret); done(); }
        });
    } });
}

const clock = time => new Date(time).toLocaleString('en-GB', { dateStyle: 'medium', timeStyle: 'short' });
const portName = id => (ports.find(id) || { name: 'a port that is gone' }).name;

function lastText(last) {
    if (!last) return 'nothing was sent since the start of DezKVM';
    const what = '“' + (SHORT[last.event] || last.event) + '” ' + clock(last.time);
    return last.problem ? what + ' failed: ' + last.problem + (last.again ? '. It is sent again soon' : '') : 'last sent ' + what;
}

export function newWebhookList() {
    const list = newList('None yet.');
    let hooks = [];
    const draw = () => list.draw(hooks.map(hookRow));
    const load = async () => { hooks = await api('GET', '/api/v1/webhooks'); draw(); };
    ports.onChange(uuid => { if (!uuid && hooks.length) draw(); }); // for the names
    const again = () => load().catch(toastError);

    async function test(hook, button) {
        button.disabled = true;
        try {
            const result = await api('POST', '/api/v1/webhooks/' + hook.id + '/test');
            toast(result.problem ? 'It did not work: ' + result.problem : hook.name + ' got the test', result.problem ? 'error' : 'success');
        } catch (err) { toastError(err); }
        again();
    }
    async function remove(hook) {
        if (!await confirmBox({ title: 'Remove ' + hook.name + '?', action: 'Remove', danger: true, text: 'It gets no more events, also none that are waiting now.' })) return;
        try { await api('DELETE', '/api/v1/webhooks/' + hook.id); } catch (err) { toastError(err); }
        again();
    }
    function hookRow(hook) {
        const testing = h('button', { class: 'v-btn small', type: 'button', onclick: () => test(hook, testing) }, 'Test');
        return row(icon('plug'), hook.name, [
            hook.url,
            hook.events.map(e => SHORT[e] || e).join(', '),
            (hook.ports || []).length ? hook.ports.map(portName).join(', ') : 'all ports',
            lastText(hook.last),
            hook.waiting && hook.waiting + ' waiting'
        ].filter(Boolean).join(' · '),
        h('div', { class: 'v-buttons' }, testing, h('button', { class: 'v-btn small', type: 'button', onclick: () => remove(hook) }, 'Remove')));
    }
    return { el: list.el, load, add: () => addWebhook(again) };
}
