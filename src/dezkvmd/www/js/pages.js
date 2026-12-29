/*
    pages.js — the small pages: image library, terminal, AI agents, API keys,
    activity and the own account
*/
import { h, api, setText, show, toast, submitting } from './util.js';
import { account, ports } from './ports.js';
import { newPage, section, moreLink } from './page.js';
import { newTerminalBox } from './terminal.js';
import { newAgentList, newKeyList, agentAddress, scriptAddress, scriptFiles } from './host-agents.js';
import { newActivityList } from './activity.js';
import { rightsText } from './host-users.js';
import { icon } from './icons.js';
import { jobs, newJobList } from './jobs.js';
import { newLibrary } from './library.js';

/* -------------------------------------------------------- image library */

let library = null, libraryVisible = false;
export const libraryPage = {
    title: 'Image library',
    build() {
        const actions = h('div', { class: 'pg-actions' },
            h('button', { class: 'v-btn', title: 'Write a file of this computer to a USB drive without keeping it here', onclick: () => library.writeFile() }, 'Write a local file'),
            h('button', { class: 'v-btn primary', onclick: () => library.choose() }, icon('upload', 14), 'Add images'));
        const page = newPage(this.title, actions);
        library = newLibrary('', page.el);
        const running = newJobList(job => job.kind === 'image', 2);
        const draw = () => { if (libraryVisible) running.draw(); };
        jobs.onChange(draw);
        ports.onChange(draw);
        this.draw = draw;
        page.body.append(h('div', { class: 'lib-page' }, running.el, library.el));
        return page.el;
    },
    setVisible(on) { libraryVisible = on; library.setVisible(on); this.draw(); }
};

/* ------------------------------------------------------------- terminal */

let box = null;
export const terminalPage = {
    title: 'Terminal',
    build() {
        box = newTerminalBox(() => {});
        return newPage(this.title, account.administration && moreLink('SSH key and known servers', 'settings/security'), h('div', { class: 'narrow-part' }, box.el)).el;
    },
    setVisible(on) { if (on) box.opened(); }
};

/* ----------------------------------------------- AI agents and API keys */

// newOnes makes the list, for the own ones and for those of others
function tokenPage(title, newOnes, add, own, foreign, about) {
    let mine = null, others = null, rest = null;
    return {
        title,
        build() {
            mine = newOnes(token => token.user === account.id);
            others = newOnes(token => token.user !== account.id);
            rest = section(foreign, null, others.el);
            const page = newPage(title, h('button', { class: 'v-btn primary', onclick: mine.add }, add),
                section('', null, about()), section(own, null, mine.el), rest);
            page.body.classList.add('flush');
            return page.el;
        },
        setVisible(on) {
            if (!on) return;
            mine.load();
            show(rest, account.administration);
            if (account.administration) others.load();
        }
    };
}

export const agentsPage = tokenPage('AI agents', newAgentList, 'Add an agent', 'Your agents', 'Agents of other users', () => [
    h('p', { class: 'lead' }, 'An agent such as Claude Code can see the screens and use the computers behind this KVM. Every agent gets its own ' +
        'access token, which says what it may do. It can never do more than you.'),
    h('p', { class: 'v-note' }, 'MCP address: ', h('code', null, agentAddress()))
]);

export const keysPage = tokenPage('API keys', newKeyList, 'Add an API key', 'Your keys', 'Keys of other users', () => [
    h('p', { class: 'lead' }, 'Your own scripts and programs can use the computers behind this KVM without an AI agent: take screenshots, wait for a picture, type, ' +
        'click, copy files and press the power button. Every script gets its own key, which says what it may do. It can never do more than you.'),
    h('p', { class: 'v-note' }, 'REST API: ', h('code', null, scriptAddress())),
    scriptFiles()
]);

/* ------------------------------------------------------------- activity */

let log = null, active = false;
export const activityPage = {
    title: 'Activity logs',
    build() {
        const place = h('div', { class: 'narrow-part wide' });
        const filter = h('select', { 'aria-label': 'Port', onchange: () => choose(filter.value) });
        const fill = () => {
            const now = filter.value;
            filter.replaceChildren(h('option', { value: '' }, 'All ports'), ...ports.all.map(p => h('option', { value: p.uuid }, p.name)));
            filter.value = ports.find(now) ? now : '';
        };
        function choose(port) {
            if (log) log.close();
            log = newActivityList(port);
            place.replaceChildren(log.el);
            log.setVisible(active);
        }
        ports.onChange(fill);
        fill();
        choose('');
        const page = newPage(this.title, filter, place);
        return page.el;
    },
    setVisible(on) { active = on; log.setVisible(on); }
};

/* ---------------------------------------------------------- own account */

let drawAccount = () => {};
export const accountPage = {
    title: 'Your account',
    build() {
        const name = h('b'), rights = h('p', { class: 'v-note' });
        const field = (id, label, autocomplete) => [h('label', { for: id }, label), h('input', { type: 'password', id, autocomplete, required: true })];
        const user = h('input', { type: 'text', autocomplete: 'username', hidden: true });
        const form = h('form', { class: 'st-form' }, user,
            field('acOld', 'Current password', 'current-password'), field('acNew', 'New password', 'new-password'), field('acNew2', 'New password again', 'new-password'),
            h('small', null, 'At least 4 characters. All your other logins end.'), h('div', { class: 'mt-error', role: 'alert' }),
            h('button', { class: 'v-btn primary', type: 'submit' }, 'Change password'));
        submitting(form, async () => {
            const value = id => form.querySelector('#' + id).value;
            if (value('acNew') !== value('acNew2')) throw new Error('The two new passwords are different.');
            await api('POST', '/api/v1/account/password', { old_password: value('acOld'), new_password: value('acNew') });
            form.reset();
            drawAccount();
            toast('Password changed');
        });
        drawAccount = () => { setText(name, account.name); setText(rights, rightsText(account)); user.value = account.name; };
        ports.onChange(drawAccount);
        const page = newPage(this.title, null, section('', null, name, rights), section('Password', null, form));
        page.body.classList.add('flush');
        return page.el;
    },
    setVisible(on) { if (on) drawAccount(); }
};
