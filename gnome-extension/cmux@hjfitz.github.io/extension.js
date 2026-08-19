import St from 'gi://St';
import Gio from 'gi://Gio';
import Clutter from 'gi://Clutter';
import GObject from 'gi://GObject';
import {Extension} from 'resource:///org/gnome/shell/extensions/extension.js';
import * as Main from 'resource:///org/gnome/shell/ui/main.js';
import * as PanelMenu from 'resource:///org/gnome/shell/ui/panelMenu.js';
import * as PopupMenu from 'resource:///org/gnome/shell/ui/popupMenu.js';

const BUS_NAME = 'io.github.hjfitz.cmux';
const OBJ_PATH = '/io/github/hjfitz/cmux';
const IFACE = 'io.github.hjfitz.cmux.Status1';

const GLYPH = {
    busy: '●',
    starting: '◌',
    waiting_input: '◐',
    idle: '○',
    exited: '✔',
    crashed: '✕',
};

const Indicator = GObject.registerClass(
class CmuxIndicator extends PanelMenu.Button {
    _init() {
        super._init(0.0, 'cmux');
        this._label = new St.Label({
            text: '✳ –',
            y_align: Clutter.ActorAlign.CENTER,
            style_class: 'cmux-label',
        });
        this.add_child(this._label);

        this._proxy = new Gio.DBusProxy({
            g_connection: Gio.DBus.session,
            g_name: BUS_NAME,
            g_object_path: OBJ_PATH,
            g_interface_name: IFACE,
            g_flags: Gio.DBusProxyFlags.NONE,
        });
        this._proxy.init_async(0, null, () => this._refresh());
        this._propsId = this._proxy.connect('g-properties-changed', () => this._refresh());
        this._ownerId = this._proxy.connect('notify::g-name-owner', () => this._refresh());
        this.menu.connect('open-state-changed', (_menu, open) => {
            if (open)
                this._rebuildMenu();
        });
    }

    _cached(name) {
        return this._proxy.get_cached_property(name)?.unpack();
    }

    _refresh() {
        const up = this._proxy.g_name_owner !== null && this._cached('DaemonConnected') === true;
        const running = this._cached('RunningCount') ?? 0;
        const waiting = this._cached('WaitingCount') ?? 0;
        this._label.text = up ? `✳ ${running}·${waiting}` : '✳ –';
        this.opacity = up ? 255 : 120;
        if (up && waiting > 0)
            this._label.add_style_class_name('cmux-waiting');
        else
            this._label.remove_style_class_name('cmux-waiting');
    }

    _rebuildMenu() {
        this.menu.removeAll();
        let instances = [];
        try {
            instances = JSON.parse(this._cached('InstancesJSON') ?? '[]');
        } catch {
            instances = [];
        }
        if (instances.length === 0) {
            this.menu.addMenuItem(new PopupMenu.PopupMenuItem('no instances', {reactive: false}));
            return;
        }
        for (const inst of instances) {
            const glyph = GLYPH[inst.status] ?? '?';
            const name = inst.title || inst.name;
            const reason = inst.waitingFor ? `  (${inst.waitingFor})` : '';
            this.menu.addMenuItem(new PopupMenu.PopupMenuItem(`${glyph} ${name}${reason}`, {reactive: false}));
        }
    }

    destroy() {
        this._proxy.disconnect(this._propsId);
        this._proxy.disconnect(this._ownerId);
        this._proxy = null;
        super.destroy();
    }
});

export default class CmuxExtension extends Extension {
    enable() {
        this._indicator = new Indicator();
        Main.panel.addToStatusArea(this.uuid, this._indicator);
    }

    disable() {
        this._indicator?.destroy();
        this._indicator = null;
    }
}
