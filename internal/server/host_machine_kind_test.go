package server

import "testing"

func TestClassifyDarwinMachineOutput(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "apple silicon macbook pro via product-name",
			in: `"model" = <"Mac15,6">
"product-name" = <"MacBook Pro (14-inch, Nov 2023)">`,
			want: "laptop",
		},
		{
			name: "mac mini via model",
			in:   `"model" = <"Macmini9,1">`,
			want: "mini",
		},
		{
			name: "mac studio",
			in:   `"product-name" = <"Mac Studio (2023)">`,
			want: "workstation",
		},
		{
			name: "imac",
			in:   `"model" = <"iMac21,1">`,
			want: "desktop",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyDarwinMachineOutput(tc.in); got != tc.want {
				t.Fatalf("classifyDarwinMachineOutput(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestClassifyLinuxMachineInputs(t *testing.T) {
	if got := classifyLinuxMachineInputs(linuxMachineInputs{
		procVersion: "Linux version 5.15.153.1-microsoft-standard-WSL2",
	}); got != "desktop" {
		t.Fatalf("WSL machine kind = %q, want desktop", got)
	}

	if got := classifyLinuxMachineInputs(linuxMachineInputs{
		deviceTreeModel: "Raspberry Pi 5 Model B Rev 1.0",
	}); got != "board" {
		t.Fatalf("Raspberry Pi machine kind = %q, want board", got)
	}

	if got := classifyLinuxMachineInputs(linuxMachineInputs{
		dmiSysVendor:   "Amazon EC2",
		dmiChassisType: "1",
	}); got != "cloud" {
		t.Fatalf("EC2 machine kind = %q, want cloud", got)
	}

	if got := classifyLinuxMachineInputs(linuxMachineInputs{
		dmiSysVendor:   "LENOVO",
		dmiChassisType: "10",
	}); got != "laptop" {
		t.Fatalf("ThinkPad chassis 10 machine kind = %q, want laptop", got)
	}
}
