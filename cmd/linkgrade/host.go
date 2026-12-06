package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type networkDevice struct {
	name     string
	received uint64
	sent     uint64
}

func writeHostNetwork(w io.Writer, hostProc string) {
	devices, err := hostNetwork(filepath.Join(hostProc, "1/net/dev"))
	fmt.Fprintf(w, "# TYPE linkgrade_host_network_up gauge\nlinkgrade_host_network_up %d\n", metricBool(err == nil))
	if err != nil {
		return
	}
	fmt.Fprintln(w, "# TYPE linkgrade_host_network_receive_bytes_total counter")
	fmt.Fprintln(w, "# TYPE linkgrade_host_network_transmit_bytes_total counter")
	for _, device := range devices {
		name := strings.NewReplacer("\\", "\\\\", `"`, `\"`).Replace(device.name)
		fmt.Fprintf(w, "linkgrade_host_network_receive_bytes_total{device=\"%s\"} %d\n", name, device.received)
		fmt.Fprintf(w, "linkgrade_host_network_transmit_bytes_total{device=\"%s\"} %d\n", name, device.sent)
	}
}

func hostNetwork(path string) ([]networkDevice, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var devices []networkDevice
	for scanner.Scan() {
		left, right, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		name := strings.TrimSpace(left)
		values := strings.Fields(right)
		if len(values) != 16 || name == "" {
			return nil, fmt.Errorf("malformed network counters for %q", name)
		}
		received, receiveErr := strconv.ParseUint(values[0], 10, 64)
		sent, sendErr := strconv.ParseUint(values[8], 10, 64)
		if receiveErr != nil || sendErr != nil {
			return nil, fmt.Errorf("invalid network counters for %q", name)
		}
		devices = append(devices, networkDevice{name, received, sent})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(devices) == 0 {
		return nil, fmt.Errorf("no interfaces in %s", path)
	}
	return devices, nil
}
