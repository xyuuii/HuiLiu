package main

import (
	"encoding/binary"
	"os/exec"
	"syscall"
	"testing"
)

// Mock system TCP tables only. No process discovery, kill or open sockets.
func TestGuardWindowsListener(t *testing.T) {
	const port = 18687
	v4 := func(address, pid uint32, listenPort uint16) []byte {
		row := make([]byte, 24)
		binary.LittleEndian.PutUint32(row, 2)
		binary.BigEndian.PutUint32(row[4:], address)
		binary.BigEndian.PutUint16(row[8:], listenPort)
		binary.LittleEndian.PutUint32(row[20:], pid)
		return row
	}
	listeners := func(rows ...[]byte) []byte {
		table := make([]byte, 4)
		binary.LittleEndian.PutUint32(table, uint32(len(rows)))
		for _, row := range rows {
			table = append(table, row...)
		}
		return table
	}
	local := v4(0x7f000001, 51234, port)
	other := v4(0, 80, 8080)
	v6 := make([]byte, 56)
	binary.BigEndian.PutUint16(v6[20:], port)
	binary.LittleEndian.PutUint32(v6[48:], 2)
	binary.LittleEndian.PutUint32(v6[52:], 51234)
	for _, tc := range []struct {
		label string
		af    int
		table []byte
		pid   uint32
		ok    bool
	}{
		{"empty", syscall.AF_INET, listeners(), 0, true},
		{"loopback", syscall.AF_INET, listeners(other, local), 51234, true},
		{"unrelated port", syscall.AF_INET, listeners(other), 0, true},
		{"conflicting process", syscall.AF_INET, listeners(local, v4(0x7f000001, 55, port)), 0, false},
		{"duplicate", syscall.AF_INET, listeners(local, local), 0, false},
		{"unknown owner", syscall.AF_INET, listeners(v4(0x7f000001, 0, port)), 0, false},
		{"wildcard", syscall.AF_INET, listeners(v4(0, 51234, port)), 0, false},
		{"other IP", syscall.AF_INET, listeners(v4(0x7f000002, 51234, port)), 0, false},
		{"IPv6 collision", syscall.AF_INET6, listeners(v6), 0, false},
		{"truncated", syscall.AF_INET, listeners(local)[:27], 0, false},
		{"invalid count", syscall.AF_INET, []byte{255, 255, 255, 255}, 0, false},
		{"bad header", syscall.AF_INET, nil, 0, false},
	} {
		id, err := guardListener(tc.table, tc.af, port)
		if (err == nil) != tc.ok || id != tc.pid {
			t.Errorf("%s: unexpected result %d %v", tc.label, id, err)
		}
	}
}

func TestGuardWindowsLaunchOptions(t *testing.T) {
	cmd := &exec.Cmd{}
	guardStart(cmd)
	attr := cmd.SysProcAttr
	const flags = 0x08000000 | syscall.CREATE_NEW_PROCESS_GROUP
	if attr == nil || attr.CreationFlags&flags != flags || !attr.HideWindow || !attr.NoInheritHandles || attr.CmdLine != "" {
		t.Fatal("guard did not isolate child window, handles and process group")
	}
}
