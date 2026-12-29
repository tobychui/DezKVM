/*
    page-overview.js — the start page: the host at the left, and the ports, who
    uses them, what happened and how busy the host is
*/
import { h, setText, show, formatBytes } from './util.js';
import { icon } from './icons.js';
import { account, host, ports, PORT_STATES, canConnect, portProblems, warningText, dismissWarning } from './ports.js';
import { machineName, machineSymbol } from './machines.js';
import { newPage, section, moreLink, fact, facts } from './page.js';
import { newPortPictures, newPortGrid } from './port-pictures.js';
import { usedBy, noPorts } from './page-ports.js';
import { newSummaryLoop, newUsageCharts, newMeter, heat, percent, traffic, addressOf, duration } from './host-stats.js';
import { newActivityList } from './activity.js';
import { newPeopleList } from './page-sessions.js';
import { jobs, newJobList } from './jobs.js';
import { newFileUploadList } from './file-uploads.js';
import { uploads } from './uploads.js';
import { live } from './live.js';

const PICTURE_MS = 10000;
const ENTRIES = 6;
const pictures = newPortPictures(PICTURE_MS);

/* ------------------------------------------------------------- the host */

function meterRow(name) {
    const value = h('span'), note = h('small'), meter = newMeter(name);
    return {
        el: h('div', { class: 'ov-meter' }, h('div', null, h('span', null, name), value), meter.el, note),
        set(p, text, more = '') { setText(value, text); setText(note, more); meter.set(p); }
    };
}

function newHostColumn() {
    const name = h('h2'), model = h('p');
    const list = { address: fact('Address'), uptime: fact('Uptime'), heat: fact('Temperature'), system: fact('System') };
    const cpu = meterRow('CPU'), memory = meterRow('Memory'), storage = meterRow('Storage');
    const down = fact('Download'), up = fact('Upload');
    return {
        el: h('aside', { class: 'ov-host' },
            name, model, facts(Object.values(list)),
            h('div', { class: 'ov-meters' }, cpu.el, memory.el, storage.el),
            facts([down, up]), moreLink('System health', 'health')),
        drawName() { setText(name, host.name || 'DezKVM'); },
        draw(s) {
            setText(model, s.model || s.hostname);
            const net = (s.net || []).filter(n => n.up && addressOf(n));
            list.address.set(net.length ? addressOf(net[0]) : '');
            list.uptime.set(duration(s.uptime));
            const hot = heat(s);
            list.heat.value.replaceChildren(hot ? h('span', { class: 'mt-status ' + hot.level, title: hot.text }, hot.degrees) : '–');
            list.system.set(s.os);
            cpu.set(s.cpu, s.cpu_ready ? s.cpu.toFixed(0) + '%' : '…', 'Load ' + s.load.map(l => l.toFixed(2)).join(' / '));
            const ram = percent(s.ram_used, s.ram_total);
            memory.set(ram, ram.toFixed(0) + '%', formatBytes(s.ram_used) + ' of ' + formatBytes(s.ram_total));
            show(storage.el, !!s.disk);
            if (s.disk) {
                const disk = percent(s.disk.used, s.disk.total);
                storage.set(disk, disk.toFixed(0) + '%', formatBytes(s.disk.used) + ' of ' + formatBytes(s.disk.total));
            }
            down.set(traffic(s, 'rx_bps'));
            up.set(traffic(s, 'tx_bps'));
        }
    };
}

/* ------------------------------------------------------------ the ports */

function newTile(uuid) {
    const picture = pictures.of(uuid);
    const dot = h('span', { class: 'status-dot' }), name = h('b'), sub = h('small'), symbol = h('span', { class: 'ov-machine' });
    const el = h('a', { class: 'ov-port' }, picture.el, h('span', { class: 'ov-port-text' }, dot, h('span', { class: 'row-text' }, name, sub), symbol));
    let shown = '';
    return {
        el,
        update(port) {
            picture.update(port);
            if (canConnect(port)) el.href = '#/port/' + uuid; else el.removeAttribute('href');
            el.classList.toggle('gone', port.state === 'disconnected');
            dot.className = 'status-dot ' + PORT_STATES[port.state].dot;
            setText(name, port.name);
            const users = usedBy(port);
            setText(sub, [port.state === 'ready' && machineName(port.machine) || PORT_STATES[port.state].text, users].filter(Boolean).join(' · '));
            if (shown === machineSymbol(port.machine)) return;
            shown = machineSymbol(port.machine);
            symbol.replaceChildren(icon(shown, 18));
        }
    };
}

function countText() {
    const count = {};
    for (const p of ports.all) count[p.state] = (count[p.state] || 0) + 1;
    return Object.keys(PORT_STATES).filter(s => count[s]).map(s => count[s] + ' ' + PORT_STATES[s].text.toLowerCase().replace('…', '')).join(' · ');
}

// What somebody should look at
function troubles(summary) {
    const list = [];
    for (const port of ports.all) {
        if (port.warning) list.push([port.name + ': ' + warningText(port.warning), account.may('input', port.uuid) && h('button', { class: 'v-link', onclick: () => dismissWarning(port.uuid) }, 'Dismiss')]);
        for (const text of portProblems(port)) list.push([port.name + ' · ' + text]);
    }
    if (!summary) return list;
    const hot = heat(summary), disk = summary.disk && percent(summary.disk.used, summary.disk.total);
    if (hot && hot.level === 'critical') list.push(['The host is hot: ' + hot.degrees + '. Look at its cooling.']);
    if (disk >= 90) list.push(['The storage of the host is ' + disk.toFixed(0) + '% full.']);
    return list;
}

/* ------------------------------------------------------------- the page */

let summary = null, visible = false, parts = null;

function drawTroubles() {
    const list = troubles(summary), key = JSON.stringify(list.map(([text]) => text));
    show(parts.notes, list.length > 0);
    if (key === parts.notesKey) return; // they hold buttons
    parts.notesKey = key;
    parts.notes.replaceChildren(...list.map(([text, button]) => h('div', { class: 'note warn' }, text, ' ', button)));
}

const loop = newSummaryLoop(s => { summary = s; parts.column.draw(s); drawTroubles(); });

function drawVisible() {
    const admin = account.administration;
    show(parts.column.el, admin);
    show(parts.usage, admin);
    loop.set(visible && admin);
    parts.charts.setVisible(visible && admin);
}

export const overviewPage = {
    title: 'Overview',
    build() {
        const tiles = h('div', { class: 'ov-ports' }), none = h('p', { class: 'v-note', hidden: true });
        const count = h('span', { class: 'v-quiet' });
        const drawTiles = newPortGrid(tiles, newTile, pictures);
        const column = newHostColumn(), charts = newUsageCharts(190), activity = newActivityList('', ENTRIES), people = newPeopleList();
        const running = newJobList(() => true, 3), sending = newFileUploadList();
        const jobsPart = section('Uploads, copies and images', null, sending.el, running.el);
        const usage = section('Usage', charts.range, charts.el);
        parts = { column, charts, activity, people, usage, notes: h('div', { class: 'ov-notes', hidden: true }), notesKey: '' };

        const drawJobs = () => { running.draw(); sending.draw(); show(jobsPart, !running.el.hidden || !sending.el.hidden); };
        const draw = () => {
            column.drawName();
            people.draw();
            if (!ports.loaded) return;
            setText(count, countText());
            show(none, !ports.all.length);
            setText(none, noPorts());
            drawTiles();
            drawTroubles();
            drawJobs(); // they show the names of the ports
        };
        ports.onChange(draw);
        jobs.onChange(drawJobs);
        uploads.onChange(drawJobs);
        live.on('host', () => column.drawName());
        live.on('hello', drawVisible);
        draw();
        drawJobs();

        const page = newPage(this.title, null, h('div', { class: 'ov' }, column.el, h('div', { class: 'ov-main' }, parts.notes,
            section('KVM ports', [count, moreLink('All ports', 'ports')], tiles, none), jobsPart,
            h('div', { class: 'ov-pair' }, section('Active sessions', moreLink('Show', 'sessions'), people.el),
                section('Latest activity', moreLink('All activity', 'activity'), activity.el)),
            usage)));
        page.body.classList.add('flush', 'mt-root');
        return page.el;
    },
    setVisible(on) {
        visible = on;
        pictures.setVisible(on);
        parts.activity.setVisible(on);
        parts.people.setVisible(on);
        drawVisible();
    }
};
