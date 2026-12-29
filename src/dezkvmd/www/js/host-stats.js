/*
    host-stats.js — how busy the host is: live tiles and the usage charts

    The page about the system health and the Hosts panel of the viewer show
    all of it, the overview some parts.
    Backend: mod/hostmgr (/api/v1/host/...)
*/
import { h, api, setText, formatBytes, formatBits } from './util.js';
import { renderChart, niceScale, fmtBitsShort } from './charts.js';

const SUMMARY_MS = 2000;
const HISTORY_MS = 10000;
const RANGES = { '1h': ['Last hour', 3600], '24h': ['Last 24 hours', 86400] };

const CHARTS = [
    {
        title: 'CPU and memory', label: 'CPU and memory usage in percent',
        scale: () => ({ max: 100, ticks: [0, 25, 50, 75, 100] }),
        fmt: v => v.toFixed(v >= 10 ? 0 : 1) + '%', axisFmt: v => v + '%',
        series: [['CPU', p => p.CPU], ['Memory', p => p.RAM]]
    },
    {
        title: 'Network throughput', label: 'Network throughput in bits per second',
        scale: points => niceScale(points.reduce((max, p) => Math.max(max, p.RX, p.TX), 0)),
        fmt: formatBits, axisFmt: fmtBitsShort,
        series: [['Download', p => p.RX], ['Upload', p => p.TX]]
    }
];

let cpuName = null; // asked once, it does not change

/* -------------------------------------------------------------- helpers */

// Runs fn now and then every ms, but only while it is switched on and the
// page is in front. set(true) starts it, set(false) stops it.
export function repeat(fn, ms) {
    let timer = 0, busy = false;
    const run = async () => {
        if (!timer || busy || document.hidden) return;
        busy = true;
        try { await fn(); } catch (err) { console.warn('Host:', err.message || err); }
        busy = false;
    };
    return {
        set(on) {
            if (on === !!timer) return;
            clearInterval(timer);
            timer = on ? setInterval(run, ms) : 0;
            // Catch up at once when the tab becomes visible again
            document[on ? 'addEventListener' : 'removeEventListener']('visibilitychange', run);
            run();
        }
    };
}

export function duration(sec) {
    sec = Math.max(0, Math.floor(sec));
    const d = Math.floor(sec / 86400), hours = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
    if (d > 0) return d + 'd ' + hours + 'h';
    if (hours > 0) return hours + 'h ' + m + 'm';
    return m > 0 ? m + 'm' : sec + 's';
}

export const percent = (used, total) => (total > 0 ? used / total * 100 : 0);

// The hottest sensor counts
export function heat(s) {
    if (!s.temps || !s.temps.length) return null;
    const { name, celsius } = s.temps.reduce((a, b) => (b.celsius > a.celsius ? b : a));
    const [level, text] = celsius >= 80 ? ['critical', 'Hot'] : celsius >= 70 ? ['warning', 'Warm'] : ['', 'Normal'];
    return { name, level, text, degrees: celsius.toFixed(1) + ' °C' };
}

export const traffic = (s, way) => formatBits((s.net || []).reduce((sum, n) => sum + n[way], 0)); // 'rx_bps' or 'tx_bps'
export const addressOf = net => ((net.addrs || []).find(a => !a.includes(':')) || '').split('/')[0];

// Reads the numbers of now while it is switched on
export const newSummaryLoop = draw => repeat(async () => draw(await api('GET', '/api/v1/host/summary')), SUMMARY_MS);

// A bar under a text. Under 70% normal, then a warning, from 90% critical.
export function newMeter(label) {
    const fill = h('span');
    const el = h('div', { class: 'mt-meter', role: 'meter', 'aria-label': label, 'aria-valuemin': '0', 'aria-valuemax': '100' }, fill);
    return { el, set(p) {
        p = Math.max(0, Math.min(100, p || 0));
        fill.style.width = p + '%';
        el.classList.toggle('warning', p >= 70 && p < 90);
        el.classList.toggle('critical', p >= 90);
        el.setAttribute('aria-valuenow', String(Math.round(p)));
    } };
}

async function readCPUName() {
    const info = await api('GET', '/api/v1/host/cpuinfo');
    // hardwareinfo reports unknown fields as "???"
    cpuName = [info.Model, info.Hardware].map(v => (v && !v.includes('???') ? v.trim() : '')).find(Boolean) || '';
}

/* ---------------------------------------------------------------- tiles */

function newTile(label, withMeter) {
    const value = h('div', { class: 'mt-tile-value' }, '–'), sub = h('div', { class: 'mt-tile-sub' });
    const meter = withMeter && newMeter(label);
    return {
        value, sub, setMeter: meter && meter.set,
        el: h('div', { class: 'mt-tile' }, h('div', { class: 'mt-tile-label' }, label), value, meter && meter.el, sub)
    };
}

function newTiles() {
    const cpu = newTile('CPU', true), ram = newTile('Memory', true), disk = newTile('Storage', true);
    const net = newTile('Network'), temp = newTile('Temperature'), uptime = newTile('Uptime');
    const down = h('span'), up = h('span');
    const arrow = (sign, name) => h('span', { class: 'mt-arrow', 'aria-label': name }, sign);
    net.value.classList.add('mt-net-value');
    net.value.replaceChildren(h('span', { title: 'Download' }, arrow('↓', 'Download'), ' ', down),
        h('span', { title: 'Upload' }, arrow('↑', 'Upload'), ' ', up));

    function draw(s) {
        setText(cpu.value, s.cpu_ready ? s.cpu.toFixed(1) + '%' : '…');
        cpu.setMeter(s.cpu);
        setText(cpu.sub, [cpuName, s.cores ? s.cores + ' cores' : s.threads + ' threads'].filter(Boolean).join(' · ') +
            '\nLoad ' + s.load.map(l => l.toFixed(2)).join(' / '));

        const ramUsed = percent(s.ram_used, s.ram_total);
        setText(ram.value, ramUsed.toFixed(0) + '%');
        ram.setMeter(ramUsed);
        setText(ram.sub, formatBytes(s.ram_used) + ' of ' + formatBytes(s.ram_total) +
            (s.swap_total > 0 ? '\nSwap ' + formatBytes(s.swap_used) + ' of ' + formatBytes(s.swap_total) : ''));

        if (s.disk) {
            const diskUsed = percent(s.disk.used, s.disk.total);
            setText(disk.value, diskUsed.toFixed(0) + '%');
            disk.setMeter(diskUsed);
            setText(disk.sub, formatBytes(s.disk.used) + ' of ' + formatBytes(s.disk.total) + ' (' + s.disk.path + ')');
        }

        setText(down, traffic(s, 'rx_bps'));
        setText(up, traffic(s, 'tx_bps'));
        setText(net.sub, (s.net || []).filter(n => n.up).map(n => n.name + ' ' + addressOf(n)).join('\n') || 'No interface up');

        const hot = heat(s);
        if (hot) {
            setText(temp.value, hot.degrees);
            temp.sub.replaceChildren(h('span', { class: 'mt-status ' + hot.level }, hot.text), ' · ' + hot.name);
        } else {
            setText(temp.sub, 'No sensor found');
        }

        setText(uptime.value, duration(s.uptime));
        setText(uptime.sub, s.processes + ' processes');
    }
    return { el: h('div', { class: 'mt-tiles' }, [cpu, ram, disk, net, temp, uptime].map(t => t.el)), draw };
}

/* --------------------------------------------------------------- charts */

function newChart(config, height) {
    const box = h('div', { class: 'mt-chart' });
    let asTable = false, last = null;
    const button = h('button', { class: 'mt-link', onclick: () => {
        asTable = !asTable;
        button.textContent = asTable ? 'Show chart' : 'Show table';
        draw();
    } }, 'Show table');

    function draw(history = last) {
        last = history;
        if (!history) return;
        const points = history.points || [], span = RANGES[history.range][1];
        const end = points.length ? points[points.length - 1].T : Math.floor(Date.now() / 1000);
        const scale = config.scale(points);
        renderChart(box, {
            points, step: history.step || 10, start: end - span, end, height,
            yMax: scale.max, yTicks: scale.ticks, fmt: config.fmt, axisFmt: config.axisFmt, label: config.label,
            series: config.series.map(([name, get], i) => ({ name, get, color: 'var(--mt-series-' + (i + 1) + ')' }))
        }, asTable);
    }
    // Drawn again at the new width
    let width = 0;
    new ResizeObserver(() => {
        if (!box.clientWidth || box.clientWidth === width) return;
        width = box.clientWidth;
        draw();
    }).observe(box);
    return { box, draw, el: h('div', { class: 'mt-card' }, h('div', { class: 'mt-card-head' }, h('h4', null, config.title), button), box) };
}

// The two charts and the buttons for the time they show
export function newUsageCharts(height = 210) {
    const charts = CHARTS.map(config => newChart(config, height));
    let range = '1h';

    async function readHistory() {
        const wanted = range;
        const history = await api('GET', '/api/v1/host/history?range=' + wanted);
        if (wanted !== range) return; // another one was chosen meanwhile
        for (const chart of charts) chart.draw(history);
    }
    const buttons = Object.entries(RANGES).map(([name, [text]]) => h('button', { onclick: () => choose(name) }, text));
    const mark = () => Object.keys(RANGES).forEach((name, i) => buttons[i].setAttribute('aria-pressed', String(name === range)));
    async function choose(name) {
        if (name === range) return;
        range = name;
        mark();
        for (const chart of charts) chart.box.classList.add('refreshing');
        try { await readHistory(); } catch (err) { console.warn('Host:', err.message || err); }
        for (const chart of charts) chart.box.classList.remove('refreshing');
    }
    mark();
    const loop = repeat(readHistory, HISTORY_MS);
    return {
        el: h('div', { class: 'mt-charts', style: '--mt-chart: ' + height + 'px' }, charts.map(c => c.el)),
        range: h('div', { class: 'v-switch mt-range', role: 'group', 'aria-label': 'Time in the charts' }, buttons),
        setVisible: loop.set
    };
}

/* ------------------------------------------------------------ all of it */

// chartHeight in pixels, onSummary(summary) runs with every new summary
export function newHostStats({ chartHeight, onSummary = () => {} } = {}) {
    const tiles = newTiles(), charts = newUsageCharts(chartHeight);
    const summary = newSummaryLoop(async s => {
        if (cpuName === null) await readCPUName().catch(() => { cpuName = ''; }); // only a detail
        tiles.draw(s);
        onSummary(s);
    });
    return {
        el: h('div', { class: 'mt-stats' }, tiles.el,
            h('div', { class: 'mt-section-head' }, h('h3', null, 'Usage history'), charts.range), charts.el),
        setVisible(on) { summary.set(on); charts.setVisible(on); }
    };
}
