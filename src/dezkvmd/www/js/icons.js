/*
    icons.js — line icons of the pages, 16 x 16, in the colour of the text
*/
const PATHS = {
    screen: 'M2 3h12v8H2z M6 14h4 M8 11v3',
    drive: 'M2 9h12v4H2z M3.5 9l1.5-6h6l1.5 6 M11 11h1',
    gear: 'M6.84 3.14L7.05 1.47A6.6 6.6 0 0 1 8.95 1.47L9.16 3.14A5 5 0 0 1 10.62 3.74L11.94 2.71A6.6 6.6 0 0 1 13.29 4.06L12.26 5.38A5 5 0 0 1 12.86 6.84L14.53 7.05A6.6 6.6 0 0 1 14.53 8.95L12.86 9.16A5 5 0 0 1 12.26 10.62L13.29 11.94A6.6 6.6 0 0 1 11.94 13.29L10.62 12.26A5 5 0 0 1 9.16 12.86L8.95 14.53A6.6 6.6 0 0 1 7.05 14.53L6.84 12.86A5 5 0 0 1 5.38 12.26L4.06 13.29A6.6 6.6 0 0 1 2.71 11.94L3.74 10.62A5 5 0 0 1 3.14 9.16L1.47 8.95A6.6 6.6 0 0 1 1.47 7.05L3.14 6.84A5 5 0 0 1 3.74 5.38L2.71 4.06A6.6 6.6 0 0 1 4.06 2.71L5.38 3.74A5 5 0 0 1 6.84 3.14z M8 5.9a2.1 2.1 0 1 0 0 4.2a2.1 2.1 0 1 0 0-4.2z',
    clock: 'M8 2a6 6 0 1 0 0 12a6 6 0 1 0 0-12z M8 4.8V8l2.4 1.6',
    host: 'M2 3h12v4H2z M2 9h12v4H2z M4.5 5h.1 M4.5 11h.1',
    key: 'M2 8.5a2.75 2.75 0 1 0 5.5 0a2.75 2.75 0 1 0 -5.5 0 M7.5 8.5h7 M11.5 8.5V11 M14 8.5v2',
    keyboard: 'M1.5 4h13v8h-13z M4 7h.5 M7 7h.5 M10 7h.5 M12.5 7h.1 M5 10h6',
    input: 'M1 4.8h9.3v6.7H1z M3 7.1h.1 M5.6 7.1h.1 M8.2 7.1h.1 M3.6 9.3h4 M12.2 6.6a1.5 1.5 0 0 1 3 0v3.2a1.5 1.5 0 0 1-3 0z M13.7 6.5v1',
    sound: 'M2 6h3l4-3v10l-4-3H2z M11 6a3 3 0 0 1 0 4 M12.8 4a6 6 0 0 1 0 8',
    mute: 'M2 6h3l4-3v10l-4-3H2z M11.5 6.5l3 3 M14.5 6.5l-3 3',
    power: 'M8 2v6 M4.5 4.5a5 5 0 1 0 7 0',
    terminal: 'M2 3h12v10H2z M4.5 6l2 2-2 2 M8.5 10h3',
    full: 'M2 6V2h4 M10 2h4v4 M14 10v4h-4 M6 14H2v-4',
    expand: 'M1.5 8h13 M4.5 5l-3 3 3 3 M11.5 5l3 3-3 3',
    shrink: 'M1 8h5.5 M9.5 8H15 M4 5.5L6.5 8 4 10.5 M12 5.5L9.5 8l2.5 2.5',
    eject: 'M8 3L3 9.5h10z M3 12.5h10',
    window: 'M6 2v4H2 M10 2v4h4 M14 10h-4v4 M2 10h4v4',
    clipboard: 'M4 3h8v11H4z M6 2h4v2H6z',
    text: 'M3 4V3h10v1 M8 3v10 M6.5 13h3',
    camera: 'M2 5h3l1-2h4l1 2h3v8H2z M8 7a2 2 0 1 0 0 4a2 2 0 1 0 0-4z',
    record: 'M8 2.5a5.5 5.5 0 1 0 0 11a5.5 5.5 0 1 0 0-11z M8 6a2 2 0 1 0 0 4a2 2 0 1 0 0-4z',
    left: 'M10 3L5 8l5 5',
    right: 'M6 3l5 5-5 5',
    down: 'M4 6l4 4 4-4',
    up: 'M4 10l4-4 4 4',
    close: 'M4 4l8 8 M12 4l-8 8',
    plus: 'M8 3v10 M3 8h10',
    check: 'M3 8.5l3.3 3.3L13 5',
    minus: 'M3.5 8h9',
    max: 'M3.5 3.5h9v9h-9z',
    restore: 'M3 5.8h7.2V13H3z M5.8 5.6V3H13v7.2h-2.6',
    refresh: 'M13 8a5 5 0 1 1-1.5-3.5 M13 2v3h-3',
    logout: 'M6 2H3v12h3 M7 8h7 M11 5l3 3-3 3',
    disc: 'M8 2a6 6 0 1 0 0 12a6 6 0 1 0 0-12z M8 6.7a1.3 1.3 0 1 0 0 2.6a1.3 1.3 0 1 0 0-2.6z',
    grid: 'M2 3h5v4H2z M9 3h5v4H9z M2 9h5v4H2z M9 9h5v4H9z',
    pencil: 'M3 13l.6-2.8L11 2.8l2.2 2.2-7.4 7.4z',
    crop: 'M4 1.5V12h10.5 M1.5 4H12v10.5',
    /* the menu */
    overview: 'M2 2h5v6H2z M9 2h5v4H9z M9 8h5v6H9z M2 10h5v4H2z',
    multi: 'M2 3h12v10H2z M2 7h12 M8 7v6',
    people: 'M5.7 3a2.3 2.3 0 1 0 0 4.6a2.3 2.3 0 1 0 0-4.6z M1.6 13c0-2.4 1.7-3.8 4.1-3.8s4.1 1.4 4.1 3.8 M10.8 3.2a2.2 2.2 0 0 1 0 4.3 M11.8 9.5c1.7.4 2.7 1.7 2.7 3.5',
    robot: 'M3 5.5h10v7.5H3z M8 5.5V3 M8 2.2v.1 M6 8.5v1 M10 8.5v1 M1.3 8v2.5 M14.7 8v2.5',
    pulse: 'M2 2.5h12v11H2z M3.8 8h1.9l1.3-2.7 2 5.2L10.3 8h1.9',
    log: 'M3.5 2h9v12h-9z M6 5h4 M6 8h4 M6 11h2.5',
    person: 'M8 2.2a2.8 2.8 0 1 0 0 5.6a2.8 2.8 0 1 0 0-5.6z M2.8 14c.3-2.9 2.3-4.4 5.2-4.4s4.9 1.5 5.2 4.4',
    updown: 'M5.3 6L8 3.3 10.7 6 M5.3 10L8 12.7 10.7 10',
    menu: 'M2 4h12 M2 8h12 M2 12h12',
    sidebar: 'M2 3h12v10H2z M6 3v10',
    /* the groups of the settings */
    globe: 'M8 2a6 6 0 1 0 0 12a6 6 0 1 0 0-12z M2 8h12 M8 2c1.9 1.7 2.7 3.7 2.7 6S9.9 12.3 8 14 M8 2C6.1 3.7 5.3 5.7 5.3 8S6.1 12.3 8 14',
    sun: 'M8 5.2a2.8 2.8 0 1 0 0 5.6a2.8 2.8 0 1 0 0-5.6z M8 1.4v1.3 M8 13.3v1.3 M1.4 8h1.3 M13.3 8h1.3 M3.3 3.3l.9.9 M11.8 11.8l.9.9 M3.3 12.7l.9-.9 M11.8 4.2l.9-.9',
    moon: 'M13.4 9.6A5.8 5.8 0 0 1 6.4 2.6a5.8 5.8 0 1 0 7 7z',
    contrast: 'M8 2a6 6 0 1 0 0 12a6 6 0 1 0 0-12z M8 2v12 M8 5h4.9 M8 8h6 M8 11h4.9',
    chip: 'M4 4h8v8H4z M6.5 6.5h3v3h-3z M6 4V2 M10 4V2 M6 14v-2 M10 14v-2 M4 6H2 M4 10H2 M14 6h-2 M14 10h-2',
    shield: 'M8 1.8l5 1.8v4c0 3.3-2 5.5-5 6.6-3-1.1-5-3.3-5-6.6v-4z',
    plug: 'M5.5 2v3 M10.5 2v3 M3.5 5h9v2.5a4.5 4.5 0 0 1-9 0z M8 12v2.5',
    archive: 'M2 3h12v3H2z M3 6v7.5h10V6 M6.5 9h3',
    info: 'M8 2a6 6 0 1 0 0 12a6 6 0 1 0 0-12z M8 7.3v3.5 M8 5v.1',
    wrench: 'M13.7 4.4l-2.2 2.2-2.1-2.1 2.2-2.2a3.6 3.6 0 0 0-4.6 4.7l-4.6 4.6a1.5 1.5 0 0 0 2.1 2.1l4.6-4.6a3.6 3.6 0 0 0 4.6-4.7z',
    warning: 'M8 2.2l6.4 11.3H1.6z M8 6.4v3.4 M8 11.5v.1',
    /* the image library */
    usb: 'M5.2 6.6h5.6v5.9a1.2 1.2 0 0 1-1.2 1.2H6.4a1.2 1.2 0 0 1-1.2-1.2z M6.3 6.6V2.4h3.4v4.2 M7.3 4.3v.3 M8.7 4.3v.3',
    newtab: 'M6.5 3H3v10h10V9.5 M9.3 2.5h4.2v4.2 M13.5 2.5L7.6 8.4',
    upload: 'M8 10.5V2.5 M4.8 5.5L8 2.3l3.2 3.2 M2.5 10v3.5h11V10',
    download: 'M8 2.5v8 M4.8 7.5L8 10.7l3.2-3.2 M2.5 10v3.5h11V10',
    more: 'M3.5 7.5a.5.5 0 1 0 0 1a.5.5 0 1 0 0-1z M8 7.5a.5.5 0 1 0 0 1a.5.5 0 1 0 0-1z M12.5 7.5a.5.5 0 1 0 0 1a.5.5 0 1 0 0-1z',
    trash: 'M2.5 4h11 M6 4V2.3h4V4 M4 4l.7 9.7h6.6L12 4 M6.7 6.8v4 M9.3 6.8v4',
    pause: 'M5.5 3.5v9 M10.5 3.5v9',
    play: 'M5 3l7.5 5L5 13z',
    /* the players of the file viewer */
    next: 'M4 3.5L10.5 8 4 12.5z M12.5 3.5v9',
    previous: 'M12 3.5L5.5 8l6.5 4.5z M3.5 3.5v9',
    replay: 'M3 8a5 5 0 1 0 1.5-3.5 M3 2v3h3',
    back: 'M7.7 4L3.7 8l4 4 M12.3 4l-4 4 4 4',
    forward: 'M8.3 4l4 4-4 4 M3.7 4l4 4-4 4',
    repeat: 'M2.5 7.5V6a2 2 0 0 1 2-2h8.7 M11.2 2l2 2-2 2 M13.5 8.5V10a2 2 0 0 1-2 2H2.8 M4.8 14l-2-2 2-2',
    repeatone: 'M2.5 7.5V6a2 2 0 0 1 2-2h8.7 M11.2 2l2 2-2 2 M13.5 8.5V10a2 2 0 0 1-2 2H2.8 M4.8 14l-2-2 2-2 M7.2 7.1l1-.7v3.2',
    shuffle: 'M2 4.5h1.8c3.9 0 3.9 7 7.8 7H14 M12 9.5l2 2-2 2 M2 11.5h1.8c1.2 0 2-.6 2.6-1.5 M9 6c.6-.9 1.4-1.5 2.6-1.5H14 M12 2.5l2 2-2 2',
    captions: 'M2 3h12v10H2z M4.5 10.3h3 M9.5 10.3h2 M4.5 7.7h2 M8.5 7.7h3',
    pip: 'M2 3h12v10H2z M8.5 8.2h3.5v2.8H8.5z',
    speed: 'M3.3 12.3a6 6 0 1 1 9.4 0 M8 9l2.6-3.2 M8 8.9v.2',
    queue: 'M2 4h7.5 M2 8h6 M2 12h5 M12 11V4l2.3 1.2 M12 11a1.3 1.3 0 1 1-2.6 0a1.3 1.3 0 1 1 2.6 0z',
    note: 'M6 12V3.5l7-1.3v8.3 M6 12a1.9 1.9 0 1 1-3.8 0a1.9 1.9 0 1 1 3.8 0z M13 10.5a1.9 1.9 0 1 1-3.8 0a1.9 1.9 0 1 1 3.8 0z',
    fit: 'M2 3h12v10H2z M5 6h6v4H5z',
    turnleft: 'M4 5.5h5.2a4 4 0 0 1 0 8H6.5 M6.5 3L4 5.5 6.5 8',
    turnright: 'M12 5.5H6.8a4 4 0 0 0 0 8h2.7 M9.5 3L12 5.5 9.5 8',
    flip: 'M8 2v12 M5.8 4.5v7H1.8z M10.2 4.5v7h4z',
    slides: 'M2 3h12v10H2z M6.8 5.8L10.2 8l-3.4 2.2z',
    strip: 'M2 3h12v6.5H2z M2 12.5h3 M6.5 12.5h3 M11 12.5h3',
    copy: 'M5.5 5.5H13.5V13.5H5.5z M3 10.5H2.5V2.5h8V3',
    /* kinds of computers */
    windows: 'M2 3.5l5-.7v4.7H2z M8.5 2.6l5.5-.8v5.7H8.5z M2 8.9h5v4.3l-5-.7z M8.5 8.9H14v5.3l-5.5-.8z',
    mac: 'M2 2.5h12v8H2z M2 8.3h12 M6.3 10.5l-.5 3h4.4l-.5-3',
    linux: 'M2 3h12v8H2z M4.5 5.3l1.7 1.7-1.7 1.7 M7.7 8.7h2.8 M5.5 13.5h5 M8 11v2.5'
};

const SVG = 'http://www.w3.org/2000/svg';

export function icon(name, size = 18) {
    const svg = document.createElementNS(SVG, 'svg');
    svg.setAttribute('viewBox', '0 0 16 16');
    svg.setAttribute('width', size);
    svg.setAttribute('height', size);
    svg.setAttribute('class', 'v-icon');
    svg.setAttribute('aria-hidden', 'true');
    const path = document.createElementNS(SVG, 'path');
    path.setAttribute('d', PATHS[name]);
    svg.append(path);
    return svg;
}
