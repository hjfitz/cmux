package bridge

import (
	"sync"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	busName = "io.github.hjfitz.cmux"
	objPath = dbus.ObjectPath("/io/github/hjfitz/cmux")
	iface   = "io.github.hjfitz.cmux.Status1"
)

type export struct {
	conn  *dbus.Conn
	props *prop.Properties

	mu   sync.Mutex
	last map[string]any
}

// exportDBus claims the well-known name and exports the Status1 interface.
// Returns (nil, nil) when another bridge already owns the name — the caller
// should exit quietly.
func exportDBus(logf func(string, ...any)) (*export, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}

	propsSpec := prop.Map{
		iface: {
			"RunningCount":    {Value: uint32(0), Emit: prop.EmitTrue},
			"WaitingCount":    {Value: uint32(0), Emit: prop.EmitTrue},
			"IdleCount":       {Value: uint32(0), Emit: prop.EmitTrue},
			"TotalCount":      {Value: uint32(0), Emit: prop.EmitTrue},
			"DaemonConnected": {Value: false, Emit: prop.EmitTrue},
			"InstancesJSON":   {Value: "[]", Emit: prop.EmitTrue},
		},
	}
	props, err := prop.Export(conn, objPath, propsSpec)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}

	if err := conn.Export(methods{}, objPath, iface); err != nil {
		_ = conn.Close()
		return nil, err
	}

	node := &introspect.Node{
		Name: string(objPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{
				Name:       iface,
				Properties: props.Introspection(iface),
				Methods: []introspect.Method{
					{Name: "Refresh"},
					{Name: "Focus", Args: []introspect.Arg{{Name: "name", Type: "s", Direction: "in"}}},
				},
			},
		},
	}
	if err := conn.Export(introspect.NewIntrospectable(node), objPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		_ = conn.Close()
		return nil, err
	}

	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		logf("another cmux bridge already owns %s; exiting", busName)
		_ = conn.Close()
		return nil, nil
	}

	return &export{conn: conn, props: props, last: make(map[string]any)}, nil
}

func (e *export) close() { _ = e.conn.Close() }

// publish pushes the reduced state onto the bus, emitting PropertiesChanged
// only for values that actually changed (heartbeats stay silent).
func (e *export) publish(st *state) {
	c := st.counts()
	next := map[string]any{
		"RunningCount":    c.Running,
		"WaitingCount":    c.Waiting,
		"IdleCount":       c.Idle,
		"TotalCount":      c.Total,
		"DaemonConnected": st.connected,
		"InstancesJSON":   st.instancesJSON(),
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for name, v := range next {
		if e.last[name] != v {
			e.props.SetMust(iface, name, v)
			e.last[name] = v
		}
	}
}

// methods implements the Status1 interface's callable surface.
type methods struct{}

// Refresh exists so a client can nudge the bridge; properties are already
// kept current, so it is a no-op acknowledgement.
func (methods) Refresh() *dbus.Error { return nil }

func (methods) Focus(name string) *dbus.Error {
	return dbus.NewError(busName+".Error.NotSupported", nil)
}
