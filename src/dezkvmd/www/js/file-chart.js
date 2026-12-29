/*
    file-chart.js — a chart of a CSV or TSV file

    Lines over a date or a number, bars for names. Every column has its own
    colour for as long as the file is open, the buttons with the names of the
    columns are the legend. Columns of very different sizes get a chart each:
    two scales in one chart would show what is not there.
*/
import { h, show, setText, clamp } from './util.js';

const COLOURS = 8; // --fv-1 … --fv-8 in file-viewer.css, checked for colour blindness in this order
const MOST_BARS = 50;
const APART = 20;  // so many times larger is another size

const svg = (tag, attrs, ...children) => {
    const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
    for (const [key, value] of Object.entries(attrs || {})) if (value !== undefined && value !== null) el.setAttribute(key, value);
    el.append(...children);
    return el;
};

/* ---------------------------------------------------------- the data */

const COUNTING = /^(?:id|no\.?|nr\.?|#|index|row|key|port|pid|uid|gid|zip|phone|code)$|[_ -]id$/i;
const reads = column => column.values.filter(v => v !== null);
const rises = values => values.length > 1 && values.every((v, i) => !i || v > values[i - 1]);

// What the chart starts with: { across: column or null, bars, columns }
function firstChoice({ columns, rows }) {
    const numbers = columns.filter(c => c.kind === 'number');
    let across = columns.find(c => c.kind === 'date');
    if (!across && numbers.length > 1 && numbers[0].index === 0 && rises(reads(numbers[0]))) across = numbers[0];
    if (!across) across = columns.find(c => c.kind === 'text' && new Set(rows.map(r => r[c.index])).size > 1);
    const useful = numbers.filter(c => c !== across && !COUNTING.test(c.name) && reads(c).length);
    return { across: across || null, bars: !!across && across.kind === 'text', columns: useful.length ? useful : numbers.filter(c => c !== across) };
}

// Whether a chart is likely what somebody wants to see first
export function chartable(table) {
    if (table.rows.length < 2) return false;
    const { across, bars, columns } = firstChoice(table);
    if (!across || !columns.length) return false;
    return !bars || (table.rows.length <= MOST_BARS && table.columns.filter(c => c.kind === 'text').length <= 2);
}

const sizeOf = column => reads(column).reduce((most, v) => Math.max(most, Math.abs(v)), 0);

/* ----------------------------------------------------------- scales */

function steps(min, max, count) {
    if (min === max) { const by = Math.abs(min) || 1; min -= by / 2; max += by / 2; }
    const rough = (max - min) / Math.max(1, count), size = 10 ** Math.floor(Math.log10(rough)), part = rough / size;
    const step = size * (part <= 1 ? 1 : part <= 2 ? 2 : part <= 2.5 ? 2.5 : part <= 5 ? 5 : 10);
    const from = Math.floor(min / step + 1e-9) * step, ticks = [];
    for (let i = 0; i < 60; i++) {
        const v = Number((from + i * step).toPrecision(12));
        ticks.push(v);
        if (v >= max - step * 1e-9) break;
    }
    return ticks;
}

const compact = new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 2 });
const full = new Intl.NumberFormat('en', { maximumFractionDigits: 6 });
const formatNumber = v => Math.abs(v) >= 1e15 || (v && Math.abs(v) < 1e-5) ? v.toExponential(3) : full.format(v);
const formatAxis = ticks => {
    const large = ticks.some(t => Math.abs(t) >= 10000);
    return v => large ? compact.format(v) : formatNumber(v);
};

const MINUTE = 60000, HOUR = 60 * MINUTE, DAY = 24 * HOUR;
const TIMES = [1000, 5000, 15000, 30000, MINUTE, 5 * MINUTE, 15 * MINUTE, 30 * MINUTE, HOUR, 3 * HOUR, 6 * HOUR, 12 * HOUR];
const pad = n => String(n).padStart(2, '0');

// Ticks at round times of the clock and the calendar: [[time, label]]
function timeTicks(min, max, count) {
    const rough = (max - min) / Math.max(1, count), out = [];
    const label = (t, options) => out.push([t.getTime(), t.toLocaleDateString('en-GB', options)]);
    const time = TIMES.find(s => s >= rough);
    if (time) {
        const t = new Date(min);
        t.setHours(0, 0, 0, 0);
        for (let at = t.getTime() + Math.floor((min - t) / time) * time; at <= max; at += time) {
            const d = new Date(at);
            if (d.getHours() + d.getMinutes() + d.getSeconds() === 0) label(d, { day: 'numeric', month: 'short' });
            else out.push([at, pad(d.getHours()) + ':' + pad(d.getMinutes()) + (time < MINUTE ? ':' + pad(d.getSeconds()) : '')]);
        }
    } else if (rough <= 14 * DAY) {
        const days = [1, 2, 7, 14].find(n => n * DAY >= rough), t = new Date(min);
        t.setHours(0, 0, 0, 0);
        for (; t <= max; t.setDate(t.getDate() + days)) label(t, { day: 'numeric', month: 'short' });
    } else if (rough <= 183 * DAY) {
        const months = [1, 2, 3, 6].find(n => n * 30.5 * DAY >= rough) || 6, t = new Date(min);
        t.setHours(0, 0, 0, 0);
        t.setDate(1);
        t.setMonth(Math.floor(t.getMonth() / months) * months);
        for (; t <= max; t.setMonth(t.getMonth() + months)) label(t, t.getMonth() === 0 ? { year: 'numeric' } : { month: 'short' });
    } else {
        for (const year of steps(new Date(min).getFullYear(), new Date(max).getFullYear(), count)) if (Number.isInteger(year)) out.push([new Date(year, 0, 1).getTime(), String(year)]);
    }
    return out.filter(([t]) => t >= min && t <= max);
}

function formatTime(values) {
    const some = values.slice(0, 500).filter(v => v !== null).map(v => new Date(v));
    const clock = some.some(d => d.getHours() || d.getMinutes()), seconds = some.some(d => d.getSeconds());
    return v => new Date(v).toLocaleString('en-GB', { day: 'numeric', month: 'short', year: 'numeric', ...(clock ? { hour: '2-digit', minute: '2-digit' } : {}), ...(clock && seconds ? { second: '2-digit' } : {}) });
}

/* ------------------------------------------------------ in the viewer */

export function showChart(viewer, table) {
    const { columns, rows } = table, numbers = columns.filter(c => c.kind === 'number');
    const start = firstChoice(table);
    let { across, bars } = start, apart = false, combine = 'sum', largest = false;
    if (!numbers.length) { // the number of rows is all there is to show
        const count = { index: -1, name: 'Rows', kind: 'number', values: rows.map(() => 1) };
        numbers.push(count);
        start.columns = [count];
        bars = true;
    }
    // Columns of about the same size as the first one, the others can be added
    const size = start.columns.length ? sizeOf(start.columns[0]) : 0;
    const alike = c => { const s = sizeOf(c); return s <= size * APART && s >= size / APART; };
    const on = new Map(); // column: its colour
    const colour = new Map(numbers.slice(0, COLOURS).map((c, i) => [c, i + 1]));
    const add = c => {
        const used = new Set([...on.values()]), own = colour.get(c);
        const free = own && !used.has(own) ? own : [1, 2, 3, 4, 5, 6, 7, 8].find(n => !used.has(n));
        if (!free) return false;
        colour.set(c, free);
        on.set(c, free);
        return true;
    };
    start.columns.filter(alike).slice(0, 4).forEach(add);

    /* The row of controls */
    const option = (value, text, chosen) => h('option', { value: String(value), selected: !!chosen }, text);
    const axis = h('select', { 'aria-label': 'What the chart runs along', onchange: () => {
        across = axis.value === 'row' ? null : columns[Number(axis.value)];
        bars = !!across && across.kind === 'text';
        if (on.has(across) && on.size > 1) on.delete(across);
        draw();
    } }, option('row', 'Row number', !across), columns.map(c => option(c.index, c.name, c === across)));
    const form = (value, text) => h('button', { type: 'button', onclick: () => { bars = value; draw(); } }, text);
    const lineButton = form(false, 'Lines'), barButton = form(true, 'Bars');
    const how = h('select', { 'aria-label': 'Rows with the same name', title: 'Rows with the same name', onchange: () => { combine = how.value; draw(); } },
        option('sum', 'Sum'), option('average', 'Average'), option('count', 'Number of rows'));
    const order = h('button', { class: 'fv-text-btn', type: 'button', onclick: () => { largest = !largest; draw(); } }, 'Largest first');
    const split = h('button', { class: 'fv-text-btn', type: 'button', title: 'A chart with its own scale for each column', onclick: () => { apart = !apart; draw(); } }, 'One chart each');
    viewer.tools.append(h('label', { class: 'fv-axis' }, 'Along ', axis), h('span', { class: 'fv-modes', role: 'group', 'aria-label': 'Kind of chart' }, lineButton, barButton), how, order, split);

    const chips = numbers.map(c => {
        const chip = h('button', { class: 'fv-chip', type: 'button', onclick: () => {
            if (!on.delete(c) || !on.size) add(c); // one column stays
            draw();
        } }, h('i'), c.name);
        return [c, chip];
    });
    const legend = h('div', { class: 'fv-legend', role: 'group', 'aria-label': 'Columns in the chart' }, chips.map(([, chip]) => chip));
    const area = h('div', { class: 'fv-plots' }), note = h('p', { class: 'fv-chart-note' });
    const tip = h('div', { class: 'fv-tip', role: 'status', hidden: true });
    const page = h('div', { class: 'fv-chart' }, legend, note, area, tip);
    viewer.body.append(page);

    const observer = new ResizeObserver(() => { if (page.isConnected) { if (area.clientWidth !== drawn) draw(); } else observer.disconnect(); });
    let drawn = 0;
    observer.observe(page);

    function draw() {
        drawn = area.clientWidth;
        if (!drawn) return;
        const series = [...on].map(([column, n]) => ({ column, name: column.name, colour: 'var(--fv-' + n + ')' })).sort((a, b) => a.column.index - b.column.index);
        const sizes = series.map(s => sizeOf(s.column)).filter(Boolean), differ = Math.max(...sizes) > Math.min(...sizes) * APART;
        for (const [column, chip] of chips) {
            const n = on.get(column);
            chip.setAttribute('aria-pressed', n !== undefined);
            chip.style.setProperty('--colour', n ? 'var(--fv-' + n + ')' : 'transparent');
            chip.disabled = !n && on.size >= COLOURS;
            chip.title = chip.disabled ? 'At most ' + COLOURS + ' columns at a time' : '';
        }
        lineButton.setAttribute('aria-pressed', !bars);
        barButton.setAttribute('aria-pressed', bars);
        order.setAttribute('aria-pressed', largest);
        const separate = series.length > 1 && (apart || differ);
        split.setAttribute('aria-pressed', separate);
        split.disabled = differ;
        show(split, series.length > 1);
        show(order, bars);
        show(chips[0][1].parentElement, numbers.length > 1);
        tip.hidden = true;
        area.replaceChildren();
        const groups = separate ? series.map(s => [s]) : [series];
        let text = differ ? 'These columns are of very different sizes, so each has its own chart.' : '';
        if (bars) {
            const { names, repeated } = byName();
            show(how, repeated || combine === 'count');
            if (names.length > MOST_BARS) text = 'The first ' + MOST_BARS + ' of ' + names.length.toLocaleString('en') + ' are shown. ' + text;
            drawBars(names.slice(0, MOST_BARS), groups);
        } else {
            show(how, false);
            drawLines(groups);
        }
        setText(note, text);
        show(note, !!text);
    }

    /* Bars: one group for every name */
    function byName() {
        const names = new Map();
        rows.forEach((row, i) => {
            const name = across ? (across.kind === 'date' && across.values[i] !== null ? formatTime(across.values)(across.values[i]) : (row[across.index] || '').trim() || '(empty)') : String(i + 1);
            if (names.has(name)) names.get(name).push(i); else names.set(name, [i]);
        });
        const value = (column, list) => {
            const values = list.map(i => column.values[i]).filter(v => v !== null);
            if (combine === 'count' && names.size < rows.length) return list.length;
            if (!values.length) return null;
            const sum = values.reduce((a, b) => a + b, 0);
            return Number((combine === 'average' ? sum / values.length : sum).toPrecision(12));
        };
        const list = [...names].map(([name, own]) => ({ name, rows: own.length, value: column => value(column, own) }));
        const first = [...on.keys()].sort((a, b) => a.index - b.index)[0];
        if (largest && first) {
            const sizes = new Map(list.map(x => [x, x.value(first) ?? -Infinity]));
            list.sort((a, b) => sizes.get(b) - sizes.get(a));
        }
        return { names: list, repeated: names.size < rows.length };
    }

    function drawBars(names, groups) {
        for (const series of groups) {
            const width = Math.max(260, drawn), thick = series.length === 1 ? 16 : series.length < 4 ? 12 : 8, gap = 2, room = 12;
            const values = names.map(n => series.map(s => n.value(s.column)));
            const known = values.flat().filter(v => v !== null);
            const ticks = steps(Math.min(0, ...known), Math.max(0, ...known), width < 500 ? 3 : 5), min = ticks[0], max = ticks[ticks.length - 1];
            const longest = Math.min(26, names.reduce((most, n) => Math.max(most, n.name.length), 0));
            const left = Math.min(width * 0.38, longest * 6.6 + 12), labels = series.length === 1, right = labels ? 64 : 24, top = 24;
            const each = series.length * (thick + gap) - gap + room, height = top + names.length * each + 6;
            const x = v => left + (v - min) / (max - min) * (width - left - right);
            const format = formatAxis(ticks), signs = Math.max(3, Math.floor(left / 6.6) - 1);
            const plot = svg('svg', { viewBox: `0 0 ${width} ${height}`, width, height, role: 'img', 'aria-label': 'Bars: ' + series.map(s => s.name).join(', ') + (across ? ' by ' + across.name : '') + '. The table has all values.' });
            for (const t of ticks) {
                plot.append(svg('line', { x1: x(t), x2: x(t), y1: top - 4, y2: height, class: t === 0 ? 'fv-base' : 'fv-grid' }), svg('text', { x: x(t), y: 12, 'text-anchor': 'middle' }, format(t)));
            }
            names.forEach((n, row) => {
                const y = top + row * each + room / 2;
                const group = svg('g', { class: 'fv-row', tabindex: '-1' });
                group.append(svg('rect', { x: 0, y: y - room / 2, width, height: each, class: 'fv-hit' }));
                const label = svg('text', { x: left - 8, y: y + (each - room) / 2 + 4, 'text-anchor': 'end', class: 'fv-label' }, n.name.length > signs ? n.name.slice(0, signs - 1) + '…' : n.name);
                group.append(label);
                series.forEach((s, i) => {
                    const v = values[row][i];
                    if (v === null) return;
                    group.append(svg('path', { d: barPath(x(0), x(v), y + i * (thick + gap), thick), style: 'fill:' + s.colour }));
                    if (labels) group.append(svg('text', { x: x(v) + (v < 0 ? -6 : 6), y: y + thick / 2 + 4, 'text-anchor': v < 0 ? 'end' : 'start', class: 'fv-value' }, compactIf(v)));
                });
                const tell = e => showTip(n.name, series.map((s, i) => [s, values[row][i]]), e, n.rows > 1 ? n.rows.toLocaleString('en') + ' rows' : '');
                group.addEventListener('pointermove', tell);
                group.addEventListener('pointerleave', () => { tip.hidden = true; });
                plot.append(group);
            });
            area.append(plotBox(series, groups, plot));
        }
    }

    /* Lines: the cross hair stands at the same place in every chart */
    function drawLines(groups) {
        const time = across && across.kind === 'date';
        const at = across && across.values ? across.values : rows.map((_, i) => i + 1);
        const points = rows.map((_, i) => i).filter(i => at[i] !== null).sort((a, b) => at[a] - at[b] || a - b);
        if (points.length < 2) { area.append(h('p', { class: 'fv-none' }, 'There are not enough values for a line. Try bars, or another column to run along.')); return; }
        const first = at[points[0]], last = at[points[points.length - 1]], span = last - first || 1;
        const width = Math.max(260, drawn), height = groups.length > 1 ? 170 : clamp(viewer.body.clientHeight - legend.offsetHeight - 90, 240, 420);
        const scales = groups.map(series => {
            let min = Infinity, max = -Infinity;
            for (const { column: { values } } of series) for (const i of points) { const v = values[i]; if (v !== null) { if (v < min) min = v; if (v > max) max = v; } }
            if (min > max) { min = 0; max = 1; }
            // Without the zero line only when the values are far from it
            if (min > 0 && max - min > max * 0.4) min = 0;
            const ticks = steps(min, max, height < 200 ? 3 : 5);
            return { ticks, format: formatAxis(ticks) };
        });
        const left = Math.max(...scales.map(s => Math.max(...s.ticks.map(t => s.format(t).length)))) * 6.6 + 14, right = 14, top = 10, bottom = 24;
        const x = v => left + (v - first) / span * (width - left - right);
        const count = Math.max(2, Math.floor((width - left - right) / 90));
        const xTicks = time ? timeTicks(first, last, count) : steps(first, last, count).filter(t => t >= first && t <= last && (across || Number.isInteger(t))).map(t => [t, (across && Math.abs(last) < 10000 ? String(t) : formatNumber(t))]);
        const tell = time ? formatTime(at) : v => across ? formatNumber(v) : 'Row ' + v;
        const plots = groups.map((series, n) => {
            const { ticks, format } = scales[n], min = ticks[0], max = ticks[ticks.length - 1];
            const y = v => top + (max - v) / (max - min) * (height - top - bottom);
            const plot = svg('svg', { viewBox: `0 0 ${width} ${height}`, width, height, tabindex: '0', 'data-arrows': '', role: 'img',
                'aria-label': 'Lines: ' + series.map(s => s.name).join(', ') + (across ? ' by ' + across.name : '') + '. Use the arrow keys to read values.' });
            for (const t of ticks) plot.append(svg('line', { x1: left, x2: width - right, y1: y(t), y2: y(t), class: t === 0 || (min > 0 && t === min) ? 'fv-base' : 'fv-grid' }), svg('text', { x: left - 8, y: y(t) + 4, 'text-anchor': 'end' }, format(t)));
            for (const [t, label] of xTicks) plot.append(svg('text', { x: clamp(x(t), left + 8, width - right - 12), y: height - 6, 'text-anchor': 'middle' }, label));
            for (const s of series) {
                const { d, lonely } = linePath(points, at, s.column.values, x, y, width - left - right);
                plot.append(svg('path', { d, class: 'fv-line', style: 'stroke:' + s.colour }), ...lonely.map(([cx, cy]) => svg('circle', { cx, cy, r: 3, style: 'fill:' + s.colour })));
            }
            const cross = svg('line', { y1: top, y2: height - bottom, class: 'fv-cross', visibility: 'hidden' });
            const dots = series.map(s => svg('circle', { r: 4.5, class: 'fv-dot', style: 'fill:' + s.colour, visibility: 'hidden' }));
            plot.append(cross, ...dots);
            return { plot, series, y, cross, dots };
        });
        let now = -1;
        const point = (index, e, from) => {
            now = clamp(index, 0, points.length - 1);
            const i = points[now], px = x(at[i]);
            for (const { series, y, cross, dots } of plots) {
                for (const key of ['x1', 'x2']) cross.setAttribute(key, px);
                cross.setAttribute('visibility', 'visible');
                series.forEach((s, n) => {
                    const v = s.column.values[i];
                    dots[n].setAttribute('visibility', v === null ? 'hidden' : 'visible');
                    if (v !== null) { dots[n].setAttribute('cx', px); dots[n].setAttribute('cy', y(v)); }
                });
            }
            const box = from.getBoundingClientRect();
            showTip(tell(at[i]), groups.flat().map(s => [s, s.column.values[i]]), { clientX: box.left + px * box.width / width, clientY: e ? e.clientY : box.top + 30 });
        };
        const leave = () => {
            now = -1;
            tip.hidden = true;
            for (const { cross, dots } of plots) for (const el of [cross, ...dots]) el.setAttribute('visibility', 'hidden');
        };
        for (const { plot, series } of plots) {
            plot.addEventListener('pointermove', e => {
                const box = plot.getBoundingClientRect(), value = first + ((e.clientX - box.left) * width / box.width - left) / (width - left - right) * span;
                let low = 0, high = points.length - 1;
                while (high - low > 1) { const mid = (low + high) >> 1; if (at[points[mid]] < value) low = mid; else high = mid; }
                point(value - at[points[low]] < at[points[high]] - value ? low : high, e, plot);
            });
            plot.addEventListener('pointerleave', leave);
            plot.addEventListener('blur', leave);
            plot.addEventListener('keydown', e => {
                const to = { ArrowLeft: now < 0 ? points.length - 1 : now - 1, ArrowRight: now + 1, Home: 0, End: points.length - 1 }[e.key];
                if (to === undefined) return;
                e.preventDefault();
                point(to, null, plot);
            });
            area.append(plotBox(series, groups, plot));
        }
    }

    const plotBox = (series, groups, plot) => h('figure', null, groups.length > 1 && h('figcaption', null, h('i', { style: 'background:' + series[0].colour }), series[0].name), plot);

    // Values first: who looks here has found the line already
    function showTip(title, values, e, more) {
        tip.replaceChildren(h('b', null, title), ...values.map(([s, v]) => h('div', null, h('i', { style: 'background:' + s.colour }), h('strong', null, v === null ? '–' : formatNumber(v)), h('span', null, s.name))), more ? h('small', null, more) : '');
        tip.hidden = false;
        const box = page.getBoundingClientRect(), x = e.clientX - box.left, y = e.clientY - box.top + page.scrollTop;
        tip.style.left = Math.max(4, x + 14 + tip.offsetWidth > page.clientWidth ? x - tip.offsetWidth - 14 : x + 14) + 'px';
        tip.style.top = clamp(y - tip.offsetHeight / 2, page.scrollTop + 4, Math.max(page.scrollTop + 4, page.scrollTop + page.clientHeight - tip.offsetHeight - 4)) + 'px';
    }

    draw();
}

const compactIf = v => Math.abs(v) >= 100000 ? compact.format(v) : full.format(Number(v.toPrecision(6)));

// Round at the end of the value, square where the bar starts
function barPath(from, to, y, thick) {
    const long = Math.abs(to - from), r = Math.min(4, long, thick / 2), sign = to < from ? -1 : 1;
    if (long < 0.5) return `M${from} ${y}h${sign}v${thick}h${-sign}Z`;
    return `M${from} ${y}H${to - sign * r}Q${to} ${y} ${to} ${y + r}V${y + thick - r}Q${to} ${y + thick} ${to - sign * r} ${y + thick}H${from}Z`;
}

// With more points than pixels, the lowest and the highest of each pixel are
// enough: a short peak must not get lost. A gap in the values is one in the line.
function linePath(points, at, values, x, y, wide) {
    const lonely = [];
    let d = '', run = [];
    const finish = () => {
        if (run.length === 1) lonely.push(run[0]);
        else if (run.length) d += 'M' + run.map(p => p[0].toFixed(1) + ' ' + p[1].toFixed(1)).join('L');
        run = [];
    };
    if (points.length <= wide * 2) {
        for (const i of points) {
            if (values[i] === null) finish();
            else run.push([x(at[i]), y(values[i])]);
        }
        finish();
        return { d, lonely };
    }
    let pixel = null, part = [];
    const flush = () => {
        if (!part.length) return;
        let low = part[0], high = part[0];
        for (const p of part) { if (p[1] < low[1]) low = p; if (p[1] > high[1]) high = p; }
        const keep = new Set([part[0], low, high, part[part.length - 1]]);
        run.push(...part.filter(p => keep.has(p)));
        part = [];
    };
    for (const i of points) {
        if (values[i] === null) { flush(); finish(); continue; }
        const px = x(at[i]);
        if (Math.floor(px) !== pixel) { flush(); pixel = Math.floor(px); }
        part.push([px, y(values[i])]);
    }
    flush();
    finish();
    return { d, lonely };
}
