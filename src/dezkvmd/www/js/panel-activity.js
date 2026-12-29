/*
    panel-activity.js — the Activity panel: what people and agents did on
    this port
*/
import { newActivityList } from './activity.js';

export const activityPanel = {
    title: () => 'Activity',

    build(viewer) {
        const list = newActivityList(viewer.session.uuid);
        return { el: list.el, update() {}, setVisible: list.setVisible, close: list.close };
    }
};
