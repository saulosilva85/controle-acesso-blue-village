package main

import (
	"net"
	"testing"
)

func TestPlacaVirtual(t *testing.T) {
	mac := func(s string) net.HardwareAddr { m, _ := net.ParseMAC(s); return m }
	if !virtualAdapter("Ethernet 2", mac("0a:00:27:00:00:0b")) || !virtualAdapter("vEthernet (WSL)", nil) ||
		!virtualAdapter("VMware Network Adapter VMnet1", nil) {
		t.Fatal("placa virtual não reconhecida")
	}
	// inclui o próprio servidor dentro de uma máquina virtual, que usa placa comum
	if virtualAdapter("Ethernet", mac("08:00:27:12:34:56")) || virtualAdapter("Wi-Fi", mac("3c:52:82:aa:bb:cc")) {
		t.Fatal("placa real escondida")
	}
}
