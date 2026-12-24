package encoder

import (
	"bufio"
	"strings"
	"testing"
)

func TestScanLinesCR(t *testing.T) {
	sc := bufio.NewScanner(strings.NewReader("a\rb\r\nc\nd"))
	sc.Split(scanLinesCR)
	var got []string
	for sc.Scan() {
		got = append(got, sc.Text())
	}
	if strings.Join(got, "|") != "a|b|c|d" {
		t.Fatalf("got %v", got)
	}
}
