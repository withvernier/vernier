package main

import (
	"archive/tar"
	"bytes"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"vernier/internal/viking"
)

func lab(t *testing.T) *catalog {
	t.Helper()
	c, err := seed(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func rebuild(t *testing.T, c *catalog, project string) []viking.Document {
	t.Helper()
	docs, err := c.rebuild(project)
	if err != nil {
		t.Fatal(err)
	}
	return docs
}

func TestSharedSource(t *testing.T) {
	c := lab(t)
	north, south := rebuild(t, c, "north"), rebuild(t, c, "south")
	if len(north) != 20 || len(south) != 10 {
		t.Fatal(len(north), len(south))
	}
	for _, tc := range []struct {
		docs            []viking.Document
		visible, hidden string
	}{
		{north, "Полярис", "Южная Альтаир Черновик Переписка"},
		{south, "Альтаир", "Северная Полярис Черновик Переписка Самовывоз"},
	} {
		index := viking.NewBM25Index(tc.docs)
		if len(index.Search(tc.visible, 5)) != 1 || len(index.Search(tc.hidden, 5)) != 0 {
			t.Fatal("unexpected visibility", tc.visible)
		}
	}
	pin := c.current
	path := "shared/north.md"
	if _, err := c.read("south", path, pin); err == nil {
		t.Fatal("cross-project read")
	}
	delete(c.grants["north"], path)
	if d, err := c.read("north", path, pin); err == nil || d.Title != "" || d.Body != "" {
		t.Fatal("pinned document leaked")
	}
	c.publish(pin)
	restored := rebuild(t, c, "north")
	if len(restored) != 19 || len(viking.NewBM25Index(restored).Search("Полярис Северная", 5)) != 0 {
		t.Fatal("revocation lost on rebuild")
	}
	if !slices.Equal(south, rebuild(t, c, "south")) {
		t.Fatal("unrelated project changed")
	}
}

func TestNewRevision(t *testing.T) {
	c := lab(t)
	pin := c.current
	path := "shared/ADR-01.md"
	before, err := c.read("north", path, pin)
	if err != nil {
		t.Fatal(err)
	}
	sha, err := c.repos["shared"].commit(map[string]string{"ADR-01.md": "# Срок хранения\nАрхив заказов очищается еженедельно."})
	if err != nil {
		t.Fatal(err)
	}
	next := event{2, maps.Clone(pin.refs)}
	next.refs["shared"] = sha
	c.publish(next)
	first := rebuild(t, c, "north")
	c.publish(next)
	c.publish(pin)
	restored := rebuild(t, c, "north")
	if !slices.Equal(first, restored) {
		t.Fatal("duplicate or late event changed index")
	}
	hits := viking.NewBM25Index(restored).Search("еженедельно", 5)
	if len(hits) != 1 || hits[0].URI != path || hits[0].Version != sha {
		t.Fatal(hits)
	}
	old, err := c.read("north", path, pin)
	if err != nil || old != before || old.Version == sha || !strings.Contains(old.Body, "тридцать") {
		t.Fatal("lost pinned version", err)
	}
}

func TestExportMatchesNorthOnly(t *testing.T) {
	docs := rebuild(t, lab(t), "north")
	if !slices.Equal(docs, rebuild(t, lab(t), "north")) {
		t.Fatal("fixture commits changed")
	}
	var buf bytes.Buffer
	if err := export(&buf, docs); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&buf)
	for _, doc := range docs {
		h, err := r.Next()
		if err != nil || "viking://resources/"+h.Name != resource(doc) {
			t.Fatal("unexpected manifest", err)
		}
		body, err := io.ReadAll(r)
		if err != nil || string(body) != doc.Body {
			t.Fatal("unexpected content")
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatal("extra file")
	}
}
