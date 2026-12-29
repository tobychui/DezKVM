/*
    approvals.js — the questions of agents: may they press the power button or
    write an image? They lie over everything, for everybody who can allow it,
    and are gone after 45 seconds.
*/
import { h, api, setText, show, toast, toastError } from './util.js';
import { live } from './live.js';
import { ports, account } from './ports.js';

const TOO_FAST_MS = 600; // a click that was meant for something else

const box = h('div', { id: 'approvals', hidden: true });
const open = new Map(); // id -> { el, left, until, agent }

export const approvals = {
    get count() { return open.size; },
    onChange: () => {}
};

function changed() {
    show(box, open.size > 0);
    approvals.onChange();
}

function add(request) {
    if (open.has(request.id)) return;
    const left = h('small');
    const port = ports.find(request.port);
    const buttons = [["Don't allow", false], ['Allow', true]].map(([text, allow]) =>
        h('button', { class: 'ui button' + (allow ? ' primary' : ' basic'), disabled: true, onclick: () => answer(request.id, allow) }, text));
    const el = h('div', { class: 'ap-card', role: 'alertdialog', 'aria-label': 'An agent asks' },
        h('b', null, request.agent + ' wants to ' + request.action),
        h('p', null, 'On ' + (port ? port.name : 'a port') + ', agent of ' + request.user + '.'),
        request.warning && h('p', { class: 'ap-warning' }, request.warning),
        h('footer', null, left, buttons));
    open.set(request.id, { el, left, buttons, agent: request.agent, until: performance.now() + request.seconds_left * 1000 });
    setTimeout(() => { for (const b of buttons) b.disabled = false; }, TOO_FAST_MS);
    box.append(el);
    tick();
    changed();
}

async function answer(id, allow) {
    const { buttons } = open.get(id);
    for (const b of buttons) b.disabled = true;
    try {
        await api('POST', '/api/v1/approvals/' + id, { allow });
    } catch (err) {
        toastError(err);
        if (err.status === 409) remove(id); else for (const b of buttons) b.disabled = false;
    }
}

function remove(id) {
    const request = open.get(id);
    if (!request) return null;
    open.delete(id);
    request.el.remove();
    changed();
    return request;
}

function tick() {
    for (const { left, until } of open.values()) {
        setText(left, Math.max(0, Math.ceil((until - performance.now()) / 1000)) + ' s');
    }
}

document.body.append(box);
setInterval(tick, 500);
live.on('hello', data => {
    const now = data.approvals || [];
    for (const id of [...open.keys()]) if (!now.some(r => r.id === id)) remove(id);
    now.forEach(add);
});
live.on('approval', add);
live.on('approval_over', ({ id, by, allowed }) => {
    const request = remove(id);
    if (!request) return;
    if (!by) toast('Nobody answered ' + request.agent + ' in time.', 'warning');
    else if (by !== account.name) toast(by + (allowed ? ' allowed it.' : ' did not allow it.'));
});
