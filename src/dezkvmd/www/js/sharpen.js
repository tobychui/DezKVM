/*
    sharpen.js — a sharper picture, for small text and terminals

    The capture card and the scaling to the window make thin lines soft. This
    compares the picture with an even softer copy and adds the difference
    (an unsharp mask). The browser does it as an SVG filter when it draws, so
    nothing comes later, and screenshots, recordings and the reading of text get
    the picture as it is.
*/
export const SHARPNESS = { off: 'Off', light: 'Light', strong: 'Strong' };

const AMOUNT = { light: 0.8, strong: 2 };
const RADIUS = 0.6; // in pixels of the remote screen
const ID = 'v-sharpen'; // also in viewer.css

let soft = null, sum = null;

function build() {
    const make = (name, values, ...children) => {
        const el = document.createElementNS('http://www.w3.org/2000/svg', name);
        for (const [key, value] of Object.entries(values)) el.setAttribute(key, value);
        el.append(...children);
        return el;
    };
    soft = make('feGaussianBlur', { result: 'soft' });
    sum = make('feComposite', { in: 'SourceGraphic', in2: 'soft', operator: 'arithmetic' });
    document.body.append(make('svg', { width: 0, height: 0, 'aria-hidden': 'true', style: 'position: absolute' },
        make('filter', { id: ID, x: 0, y: 0, width: '100%', height: '100%', 'color-interpolation-filters': 'sRGB' }, soft, sum)));
}

// scale is how large a pixel of the remote screen is on the page. Returns
// whether the filter is needed.
export function setSharpness(level, scale) {
    if (!AMOUNT[level]) return false;
    if (!soft) build();
    const set = (el, name, value) => { if (el.getAttribute(name) !== value) el.setAttribute(name, value); };
    // A picture that is made smaller has its softest lines in pixels of the own screen
    set(soft, 'stdDeviation', (RADIUS * Math.max(scale, 1 / window.devicePixelRatio)).toFixed(2));
    set(sum, 'k2', String(1 + AMOUNT[level]));
    set(sum, 'k3', String(-AMOUNT[level]));
    return true;
}
