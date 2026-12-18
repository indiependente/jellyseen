package config

import "testing"

func TestLoadNeedsNoVariable(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.DBPath != "jellyseen.db" {
		t.Fatalf("defaults = %+v", c)
	}
}

func TestLoadReadsAddrAndDBPath(t *testing.T) {
	t.Setenv("ADDR", ":9090")
	t.Setenv("DB_PATH", "/data/x.db")

	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":9090" || c.DBPath != "/data/x.db" {
		t.Fatalf("got %+v", c)
	}
}
