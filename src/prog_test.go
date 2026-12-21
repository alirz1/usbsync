package main

import "testing"

func TestProgRe(t *testing.T) {
	for _, l := range []string{
		"          7,864,320 100%    0.00kB/s    0:00:00 (xfr#1, ir-chk=1000/5000)",
		"      0   0%    0.00kB/s    0:00:00 (xfr#0, to-chk=10/20)",
		"  1,234,567  29%  284.00MB/s    0:11:43",
	} {
		if progRe.FindStringSubmatch(l) == nil {
			t.Errorf("no match: %q", l)
		}
	}
}
