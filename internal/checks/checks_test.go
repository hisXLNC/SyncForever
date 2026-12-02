package checks

import "testing"

func TestAll(t *testing.T) {
	for _, c := range All() {
		c := c
		t.Run(c.Group+"/"+c.Name, func(t *testing.T) {
			r := RunOne(c)
			if r.Failed {
				t.Fatal(r.Message)
			}
			if r.Skipped {
				t.Skip(r.Message)
			}
		})
	}
}
