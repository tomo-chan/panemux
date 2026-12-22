package tasks

import "testing"

func TestCheckHostAcceptsAConfiguredHost(t *testing.T) {
	svc := &Service{opts: Options{Hosts: func() []string { return []string{"dev"} }}}

	if err := svc.checkHost("dev"); err != nil {
		t.Fatal(err)
	}
}
