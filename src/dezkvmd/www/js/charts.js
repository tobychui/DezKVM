/*
    charts.js — the line charts of the host (host-stats.js)
*/

function fmtClock(unix) {
    const d = new Date(unix * 1000);
    return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
}

// Compact axis labels: 0 / 250K / 500K / 1M
export function fmtBitsShort(v) {
    if (v === 0) return '0';
    const units = ['', 'K', 'M', 'G'];
    let i = 0;
    while (v >= 1000 && i < units.length - 1) { v /= 1000; i++; }
    return (Math.round(v * 10) / 10) + units[i];
}

// Round axis maximum with 4 even steps
export function niceScale(max) {
    if (!(max > 0)) return { max: 1000, ticks: [0, 250, 500, 750, 1000] };
    const rough = max / 4;
    const mag = Math.pow(10, Math.floor(Math.log10(rough)));
    const norm = rough / mag;
    const stepNorm = norm <= 1 ? 1 : norm <= 2 ? 2 : norm <= 2.5 ? 2.5 : norm <= 5 ? 5 : 10;
    const step = stepNorm * mag;
    return { max: step * 4, ticks: [0, step, step * 2, step * 3, step * 4] };
}

function svgEl(tag, attrs) {
    const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
    Object.keys(attrs || {}).forEach(function (k) { el.setAttribute(k, attrs[k]); });
    return el;
}

/*
    Line chart: one hairline grid, 2px series lines over a light area in the
    same colour, legend above, value
    at the end of each line when the two labels do not collide, and a
    crosshair tooltip listing every series (mouse, touch, arrow keys).
    Points more than 1.5 steps apart, or with an unknown (-1) value,
    break the line instead of bridging the gap.
*/
export function renderChart(host, cfg, asTable) {
    host.textContent = '';

    const legend = document.createElement('div');
    legend.className = 'mt-legend';
    cfg.series.forEach(function (s) {
        const item = document.createElement('span');
        const key = document.createElement('i');
        key.className = 'mt-key';
        key.style.background = s.color;
        item.appendChild(key);
        item.appendChild(document.createTextNode(s.name));
        legend.appendChild(item);
    });
    host.appendChild(legend);

    const usable = cfg.points.filter(function (p) {
        return cfg.series.some(function (s) { return s.get(p) >= 0; });
    });
    if (usable.length < 2) {
        const empty = document.createElement('div');
        empty.className = 'mt-chart-empty';
        empty.textContent = 'Collecting data… a new point is added every ' + cfg.step + ' seconds.';
        host.appendChild(empty);
        return;
    }

    if (asTable) {
        host.appendChild(buildTable(cfg, usable));
        return;
    }

    const width = Math.max(280, host.clientWidth);
    const height = cfg.height;
    const m = { top: 10, right: 58, bottom: 22, left: 46 };
    const plotW = width - m.left - m.right;
    const plotH = height - m.top - m.bottom;
    const x = function (t) { return m.left + (t - cfg.start) / (cfg.end - cfg.start) * plotW; };
    const y = function (v) { return m.top + plotH - Math.min(v, cfg.yMax) / cfg.yMax * plotH; };

    const svg = svgEl('svg', {
        viewBox: '0 0 ' + width + ' ' + height,
        height: height,
        tabindex: '0',
        role: 'img',
        'aria-label': cfg.label + '. Use the arrow keys to read values.'
    });

    // Grid + y labels
    cfg.yTicks.forEach(function (v, i) {
        svg.appendChild(svgEl('line', {
            x1: m.left, x2: m.left + plotW, y1: y(v), y2: y(v),
            class: i === 0 ? 'mt-baseline' : 'mt-grid'
        }));
        const label = svgEl('text', { x: m.left - 8, y: y(v) + 4, 'text-anchor': 'end', class: 'mt-axis-text' });
        label.textContent = cfg.axisFmt(v);
        svg.appendChild(label);
    });

    // X labels: every 10 min (1 h) or 4 h (24 h), on round clock times
    const span = cfg.end - cfg.start;
    const every = span <= 3600 ? 600 : 14400;
    const tzOffset = new Date().getTimezoneOffset() * 60;
    let t = Math.ceil((cfg.start - tzOffset) / every) * every + tzOffset;
    for (; t <= cfg.end; t += every) {
        const lx = x(t);
        if (lx < m.left + 14 || lx > m.left + plotW - 14) continue;
        const label = svgEl('text', { x: lx, y: height - 4, 'text-anchor': 'middle', class: 'mt-axis-text' });
        label.textContent = fmtClock(t);
        svg.appendChild(label);
    }

    // Lines
    const gap = cfg.step * 1.5;
    cfg.series.forEach(function (s) {
        let d = '', area = '';
        let prevT = null;
        const close = function () { if (prevT !== null) area += 'L' + x(prevT).toFixed(1) + ' ' + y(0) + 'Z'; };
        cfg.points.forEach(function (p) {
            const v = s.get(p);
            if (!(v >= 0)) { close(); prevT = null; return; }
            const move = prevT === null || p.T - prevT > gap;
            const at = x(p.T).toFixed(1) + ' ' + y(v).toFixed(1);
            if (move) { close(); area += 'M' + x(p.T).toFixed(1) + ' ' + y(0); }
            area += 'L' + at;
            d += (move ? 'M' : 'L') + at;
            prevT = p.T;
        });
        close();
        svg.appendChild(svgEl('path', { d: area, class: 'mt-area', style: 'fill:' + s.color }));
        svg.appendChild(svgEl('path', { d: d, class: 'mt-line', style: 'stroke:' + s.color }));
    });

    // End values, only when they do not collide
    const last = usable[usable.length - 1];
    const ends = cfg.series.map(function (s) { return { s: s, v: s.get(last) }; })
        .filter(function (e) { return e.v >= 0; });
    const collide = ends.length === 2 && Math.abs(y(ends[0].v) - y(ends[1].v)) < 14;
    ends.forEach(function (e) {
        svg.appendChild(svgEl('circle', { cx: x(last.T), cy: y(e.v), r: 4, class: 'mt-dot', style: 'fill:' + e.s.color }));
        if (collide) return;
        const label = svgEl('text', { x: x(last.T) + 8, y: y(e.v) + 4, class: 'mt-end-text' });
        label.textContent = cfg.fmt(e.v);
        svg.appendChild(label);
    });

    // Hover layer
    const cross = svgEl('line', { y1: m.top, y2: m.top + plotH, class: 'mt-crosshair', visibility: 'hidden' });
    svg.appendChild(cross);
    const hoverDots = cfg.series.map(function (s) {
        const dot = svgEl('circle', { r: 4, class: 'mt-dot', style: 'fill:' + s.color, visibility: 'hidden' });
        svg.appendChild(dot);
        return dot;
    });
    const hit = svgEl('rect', { x: m.left, y: m.top, width: plotW, height: plotH, fill: 'transparent' });
    svg.appendChild(hit);
    host.appendChild(svg);

    const tip = document.createElement('div');
    tip.className = 'mt-tooltip';
    tip.style.display = 'none';
    host.appendChild(tip);

    let index = -1;
    function show(i) {
        index = Math.max(0, Math.min(usable.length - 1, i));
        const p = usable[index];
        const px = x(p.T);
        cross.setAttribute('x1', px);
        cross.setAttribute('x2', px);
        cross.setAttribute('visibility', 'visible');

        tip.textContent = '';
        const time = document.createElement('div');
        time.className = 'mt-tt-time';
        time.textContent = new Date(p.T * 1000).toLocaleString('en-GB', { hour: '2-digit', minute: '2-digit', second: '2-digit', month: 'short', day: 'numeric' });
        tip.appendChild(time);
        cfg.series.forEach(function (s, si) {
            const v = s.get(p);
            const dot = hoverDots[si];
            if (v >= 0) {
                dot.setAttribute('cx', px);
                dot.setAttribute('cy', y(v));
                dot.setAttribute('visibility', 'visible');
            } else {
                dot.setAttribute('visibility', 'hidden');
            }
            const row = document.createElement('div');
            row.className = 'mt-tt-row';
            const key = document.createElement('i');
            key.className = 'mt-key';
            key.style.background = s.color;
            const val = document.createElement('b');
            val.textContent = v >= 0 ? cfg.fmt(v) : 'no data';
            const name = document.createElement('span');
            name.textContent = s.name;
            row.appendChild(key);
            row.appendChild(val);
            row.appendChild(name);
            tip.appendChild(row);
        });

        // Place the tooltip beside the crosshair, inside the card
        tip.style.display = 'block';
        const scaleX = svg.getBoundingClientRect().width / width;
        const left = px * scaleX;
        const tipW = tip.offsetWidth;
        tip.style.left = (left + 12 + tipW > host.clientWidth ? left - tipW - 12 : left + 12) + 'px';
        tip.style.top = (legend.offsetHeight + 6) + 'px';
    }
    function hide() {
        index = -1;
        tip.style.display = 'none';
        cross.setAttribute('visibility', 'hidden');
        hoverDots.forEach(function (d) { d.setAttribute('visibility', 'hidden'); });
    }
    function nearest(clientX) {
        const rect = svg.getBoundingClientRect();
        const vx = (clientX - rect.left) / rect.width * width;
        const t = cfg.start + (vx - m.left) / plotW * (cfg.end - cfg.start);
        let best = 0;
        for (let i = 1; i < usable.length; i++) {
            if (Math.abs(usable[i].T - t) < Math.abs(usable[best].T - t)) best = i;
        }
        return best;
    }
    hit.addEventListener('pointermove', function (e) { show(nearest(e.clientX)); });
    hit.addEventListener('pointerleave', hide);
    svg.addEventListener('keydown', function (e) {
        if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
            e.preventDefault();
            show(index < 0 ? usable.length - 1 : index + (e.key === 'ArrowLeft' ? -1 : 1));
        } else if (e.key === 'Escape') {
            hide();
        }
    });
    svg.addEventListener('blur', hide);
}

// Table view of a chart, newest first
function buildTable(cfg, usable) {
    const wrap = document.createElement('div');
    wrap.className = 'mt-chart-table-wrap';
    const table = document.createElement('table');
    table.className = 'mt-chart-table';
    const head = table.createTHead().insertRow();
    ['Time'].concat(cfg.series.map(function (s) { return s.name; })).forEach(function (h) {
        const th = document.createElement('th');
        th.textContent = h;
        head.appendChild(th);
    });
    const body = table.createTBody();
    usable.slice().reverse().forEach(function (p) {
        const row = body.insertRow();
        row.insertCell().textContent = new Date(p.T * 1000).toLocaleString('en-GB', { hour: '2-digit', minute: '2-digit', month: 'short', day: 'numeric' });
        cfg.series.forEach(function (s) {
            const v = s.get(p);
            row.insertCell().textContent = v >= 0 ? cfg.fmt(v) : '–';
        });
    });
    wrap.appendChild(table);
    return wrap;
}
