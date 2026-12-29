/*
    page-health.js — how the host is: live numbers, usage history (both from
    host-stats.js) and its processes. Only for admins. Backend: mod/hostmgr.
*/
import { h, api, setText, formatBytes } from './util.js';
import { newHostStats, repeat, duration } from './host-stats.js';
import { newPage } from './page.js';

const PROCS_MS = 3000;

let lastSummary = null;
let lastProcs = [];
let procSort = { key: 'cpu', dir: -1 };

const line = h('p', { class: 'lead' }, 'Loading…');
const stats = newHostStats({
    onSummary: s => {
        lastSummary = s;
        setText(line, [s.hostname, s.model, s.os, s.kernel ? 'Linux ' + s.kernel : '', s.arch].filter(Boolean).join(' · '));
    }
});

/* ------------------------------------------------------- processes */

const COLUMNS = [
    ['pid', 'PID', true], ['name', 'Name'], ['user', 'User'], ['cpu', 'CPU', true, 'Share of the whole CPU (all cores = 100%)'],
    ['mem', 'Memory', true], ['threads', 'Threads', true], ['started', 'Running for', true], ['cmd', 'Command']
];

const count = h('small'), body = h('tbody', null, h('tr', null, h('td', { colSpan: 8, class: 'mt-empty' }, 'Loading processes…')));
const filterBox = h('input', { type: 'text', placeholder: 'Filter by name, user or PID', 'aria-label': 'Filter processes', oninput: renderProcs });
const kernelBox = h('input', { type: 'checkbox', role: 'switch', onchange: renderProcs });
const heads = COLUMNS.map(([key, name, number, title]) => h('th', { 'data-sort': key, class: number && 'num', title, onclick: () => sortBy(key) }, name));

const procs = repeat(async () => {
    lastProcs = (await api('GET', '/api/v1/host/processes')).processes || [];
    renderProcs();
}, PROCS_MS);

function sortBy(key) {
    if (procSort.key === key) procSort.dir = -procSort.dir;
    // Numbers start with the largest, text alphabetically
    else procSort = { key, dir: ['name', 'user', 'cmd'].includes(key) ? 1 : -1 };
    renderProcs();
}

function renderProcs() {
    const filter = filterBox.value.trim().toLowerCase();
    const showKernel = kernelBox.checked;
    const now = lastSummary ? lastSummary.time : Math.floor(Date.now() / 1000);

    let list = lastProcs.filter(function (p) {
        if (!showKernel && p.kernel) return false;
        if (!filter) return true;
        return String(p.pid) === filter ||
            p.name.toLowerCase().indexOf(filter) >= 0 ||
            p.user.toLowerCase().indexOf(filter) >= 0 ||
            p.cmd.toLowerCase().indexOf(filter) >= 0;
    });
    const key = procSort.key;
    const dir = procSort.dir;
    list.sort(function (a, b) {
        let av = a[key], bv = b[key];
        if (key === 'started') { av = -av; bv = -bv; } // "running for": older first when descending
        if (typeof av === 'string') return av.localeCompare(bv) * dir;
        return ((av > bv) - (av < bv)) * dir || (a.pid - b.pid);
    });

    const shown = lastProcs.filter(function (p) { return showKernel || !p.kernel; }).length;
    setText(count, list.length === shown ? shown + ' running' : list.length + ' of ' + shown);

    heads.forEach(function (th) {
        if (th.dataset.sort === key) th.setAttribute('aria-sort', dir > 0 ? 'ascending' : 'descending');
        else th.removeAttribute('aria-sort');
    });

    const frag = document.createDocumentFragment();
    if (list.length === 0) {
        const row = document.createElement('tr');
        const cell = row.insertCell();
        cell.colSpan = 8;
        cell.className = 'mt-empty';
        cell.textContent = filter ? 'No process matches the filter' : 'No processes';
        frag.appendChild(row);
    }
    list.forEach(function (p) {
        const row = document.createElement('tr');
        if (p.kernel) row.className = 'mt-kernel';
        const cells = [
            [String(p.pid), 'num'],
            [p.name, ''],
            [p.user, ''],
            [p.cpu.toFixed(1) + '%', 'num'],
            [formatBytes(p.rss) + ' · ' + p.mem.toFixed(1) + '%', 'num'],
            [String(p.threads), 'num'],
            [p.started ? duration(now - p.started) : '–', 'num'],
            [p.cmd, 'mt-cmd']
        ];
        cells.forEach(function (c) {
            const td = row.insertCell();
            td.textContent = c[0];
            if (c[1]) td.className = c[1];
        });
        row.lastChild.title = p.cmd;
        frag.appendChild(row);
    });
    body.replaceChildren(frag);
}

/* ------------------------------------------------------------ page */

export const healthPage = {
    title: 'System health',
    build() {
        const page = newPage(this.title, null, line, stats.el,
            h('div', { class: 'mt-section-head' }, h('h3', null, 'Processes ', count),
                h('div', { class: 'mt-proc-tools' }, filterBox, h('label', { class: 'v-toggle' }, 'Kernel threads', kernelBox))),
            h('div', { class: 'mt-card mt-proc-card' }, h('div', { class: 'mt-proc-scroll' }, h('table', { class: 'mt-proc-table' }, h('thead', null, h('tr', null, heads)), body))));
        page.body.classList.add('mt-root');
        return page.el;
    },
    setVisible(on) {
        stats.setVisible(on);
        procs.set(on);
    }
};
