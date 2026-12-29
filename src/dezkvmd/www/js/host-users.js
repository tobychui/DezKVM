/*
    host-users.js — the accounts in the settings: the list and the dialog for
    a new or changed one. See user_handlers.go.
*/
import { h, api, show, setText, confirmBox, openModal, closeModal, toastError } from './util.js';
import { newPermissionTable, permissionText } from './permissions.js';
import { account } from './ports.js';
import { icon } from './icons.js';
import { newList, row } from './page.js';

const ROLES = { operator: 'Operator', admin: 'Admin' };

// What somebody may do, in one line
export function rightsText(user) {
    if (user.role === 'admin' || user.administration) return 'May do everything';
    return [permissionText(user.ports), user.terminal && 'Terminal'].filter(Boolean).join(' · ') || 'Nothing yet';
}

function editUser(user, done) { // user is null for a new one
    const own = !!user && user.id === account.id;
    const name = h('input', { type: 'text', id: 'usName', autocomplete: 'off', maxlength: 32, value: user ? user.name : '' });
    const password = h('input', { type: 'password', id: 'usPassword', autocomplete: 'new-password', placeholder: user ? 'Stays as it is' : '' });
    const role = h('select', { id: 'usRole', disabled: own },
        h('option', { value: 'operator' }, 'Operator, may do what you choose below'),
        h('option', { value: 'admin' }, 'Admin, may do everything'));
    role.value = user ? user.role : 'operator';
    const table = newPermissionTable(user ? user.ports : {});
    const terminal = h('input', { type: 'checkbox', id: 'usTerminal' });
    terminal.checked = !!(user && user.terminal);
    const rights = h('div', { class: 'us-rights' },
        h('div', { class: 'mt-field-label' }, 'What this user may do'), table.el,
        h('div', { class: 'ui checkbox' }, terminal, h('label', { for: 'usTerminal' }, 'Use the SSH terminal')),
        h('small', null, 'It logs in on servers that know the key of this host without a password.'));
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const send = h('button', { class: 'ui primary button', type: 'submit' }, user ? 'Save' : 'Add');
    const drawRole = () => show(rights, role.value === 'operator');
    role.addEventListener('change', drawRole);
    drawRole();
    const title = user ? 'Change ' + user.name : 'Add a user';
    const box = h('form', { class: 'ui small modal', role: 'dialog', 'aria-label': title },
        h('div', { class: 'header' }, title),
        h('div', { class: 'content hs-form' },
            h('label', { class: 'mt-field-label', for: 'usName' }, 'Name'), name,
            !own && h('label', { class: 'mt-field-label', for: 'usPassword' }, user ? 'New password' : 'Password'), !own && password,
            !own && h('small', null, user ? 'A new password ends all logins of this user.' : 'At least 4 characters. The user can change it later.'),
            h('label', { class: 'mt-field-label', for: 'usRole' }, 'Role'), role,
            own && h('small', null, 'Only another admin can change your own role.'),
            rights, error),
        h('div', { class: 'actions' }, h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'), send));
    box.addEventListener('submit', async e => {
        e.preventDefault();
        setText(error, '');
        send.classList.add('loading');
        try {
            await api('POST', '/api/v1/users' + (user ? '/' + user.id : ''), {
                name: name.value, role: role.value, password: password.value, ports: table.value(), terminal: terminal.checked
            });
            closeModal(box);
            done();
        } catch (err) { setText(error, err.message); }
        send.classList.remove('loading');
    });
    openModal(box, { onHidden: () => setTimeout(() => box.remove()) });
}

export function newUserList() {
    const list = newList('Loading…');
    const load = async () => list.draw((await api('GET', '/api/v1/users')).map(userRow));
    const again = () => load().catch(toastError);

    async function remove(user) {
        const many = (n, name) => n && n + ' ' + name + (n === 1 ? '' : 's');
        const owned = [many(user.agents, 'agent'), many(user.api_keys, 'API key')].filter(Boolean);
        if (!await confirmBox({
            title: 'Remove ' + user.name + '?', action: 'Remove', danger: true,
            text: 'All logins of this user end at once' + (owned.length ? '. ' + owned.join(' and ') + ' of this user will be removed, too.' : '.')
        })) return;
        try { await api('DELETE', '/api/v1/users/' + user.id); } catch (err) { toastError(err); }
        again();
    }
    const userRow = user => row(icon('person'), user.name + (user.id === account.id ? ' (you)' : ''), rightsText(user),
        h('span', { class: 'v-tag' }, ROLES[user.role]),
        h('button', { class: 'v-btn small', type: 'button', onclick: () => editUser(user, again) }, 'Change'),
        user.id !== account.id && h('button', { class: 'v-btn small', type: 'button', onclick: () => remove(user) }, 'Remove'));
    return { el: list.el, load, add: () => editUser(null, again) };
}
