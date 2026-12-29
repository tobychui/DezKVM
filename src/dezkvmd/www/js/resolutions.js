/*
    resolutions.js — what a capture card offers: [width, height, pictures per
    second], the largest first
*/
import { api } from './util.js';

const largestFirst = (a, b) => b[0] * b[1] - a[0] * a[1] || b[2] - a[2];

export async function resolutionsOf(uuid) {
    const formats = await api('GET', '/api/v1/resolutions/' + uuid) || [];
    const format = formats.find(f => /jp/i.test(f.Format)) || formats[0];
    return ((format && format.Sizes) || []).flatMap(size => size.FPS.map(fps => [size.Width, size.Height, fps])).sort(largestFirst);
}

// All of several cards, each only once
export const allOf = lists => [...new Map(lists.flat().map(r => [r.join('x'), r])).values()].sort(largestFirst);

export const resolutionName = ([width, height, fps]) => width + ' × ' + height + ' @ ' + fps + ' Hz';
