/*
    host-terminal.js — the parts of the settings for the SSH terminal: the
    public key of the host and the servers it knows
*/
import { h, api, copyText, confirmBox, toast, toastError } from './util.js';
import { newList, row } from './page.js';

// Name in the API: host:port, with the colons of IPv6 and the port
const path = server => '/api/v1/terminal/servers/' + encodeURIComponent(server.address);

export function newKeyPart() {
    const key = h('textarea', { rows: 3, readonly: true, spellcheck: 'false', 'aria-label': 'Public key of this host' });
    const copy = h('button', { class: 'v-btn', type: 'button', onclick: () => copyText(key.value).then(() => toast('Public key copied', 'success'), toastError) }, 'Copy');
    return {
        el: h('div', { class: 'st-key' }, key, copy),
        async load() { key.value = (await api('GET', '/api/v1/terminal/key')).public_key; }
    };
}

export function newServerList() {
    const list = newList('None yet. A server is saved with its first connection.');
    const load = async () => list.draw((await api('GET', '/api/v1/terminal/servers')).map(serverRow));

    async function forget(server) {
        if (!await confirmBox({
            title: 'Forget ' + server.address + '?',
            text: 'The next connection asks again whether it is the right computer.', action: 'Forget'
        })) return;
        try { await api('DELETE', path(server)); } catch (err) { toastError(err); }
        load().catch(toastError);
    }
    async function setOld(server, box) {
        try {
            await api('POST', path(server), { old_algorithms: box.checked });
            toast('Settings saved');
        } catch (err) { toastError(err); load().catch(toastError); }
    }
    const serverRow = server => row(null, server.address, server.key_type + ' ' + server.fingerprint,
        h('label', { class: 'v-toggle', title: 'For old network gear. Others in the network may be able to break them.' }, 'Outdated algorithms',
            h('input', { type: 'checkbox', role: 'switch', checked: server.old_algorithms, onchange: e => setOld(server, e.target) })),
        h('button', { class: 'v-btn small', type: 'button', onclick: () => forget(server) }, 'Forget'));
    return { el: list.el, load };
}
