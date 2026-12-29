/*
    area.js — lets the user mark a part of the remote picture
*/
import { h, clamp } from './util.js';

const SMALLEST = 10;

// Shows the frame over the picture. Resolves to { x, y, width, height } in
// pixels of the remote screen, or to null when it was cancelled.
export function selectArea(video, hint) {
    const picture = video.pictureRect();
    if (!picture) return Promise.resolve(null);
    return new Promise(resolve => {
        const frame = h('div', { class: 'v-area-frame', hidden: true });
        const layer = h('div', { class: 'v-area' }, h('div', { class: 'v-area-hint' }, hint + ' Esc cancels.'), frame);
        let start = null, area = null;

        const point = e => ({
            x: clamp(e.clientX, picture.left, picture.left + picture.width),
            y: clamp(e.clientY, picture.top, picture.top + picture.height)
        });
        const done = result => {
            layer.remove();
            document.removeEventListener('keydown', onKey, true);
            resolve(result);
        };
        const onKey = e => {
            e.preventDefault();
            e.stopPropagation();
            if (e.key === 'Escape') done(null);
        };
        layer.addEventListener('pointerdown', e => {
            e.preventDefault();
            layer.setPointerCapture(e.pointerId);
            start = point(e);
            area = null;
        });
        layer.addEventListener('pointermove', e => {
            if (!start) return;
            const now = point(e);
            area = {
                left: Math.min(start.x, now.x), top: Math.min(start.y, now.y),
                width: Math.abs(now.x - start.x), height: Math.abs(now.y - start.y)
            };
            frame.hidden = false;
            for (const side of Object.keys(area)) frame.style[side] = area[side] + 'px';
        });
        layer.addEventListener('pointerup', () => {
            start = null;
            if (!area || area.width < SMALLEST || area.height < SMALLEST) { frame.hidden = true; return; }
            const px = value => Math.round(value / picture.scale);
            done({ x: px(area.left - picture.left), y: px(area.top - picture.top), width: px(area.width), height: px(area.height) });
        });
        document.addEventListener('keydown', onKey, true);
        document.body.append(layer);
    });
}

// Draws the picture, or a part of it, on a new canvas
export function grab(video, area) {
    const size = video.size;
    if (!size) throw new Error('There is no picture.');
    const from = area || { x: 0, y: 0, ...size };
    const canvas = h('canvas');
    canvas.width = from.width;
    canvas.height = from.height;
    canvas.getContext('2d').drawImage(video.element, from.x, from.y, from.width, from.height, 0, 0, from.width, from.height);
    return canvas;
}
