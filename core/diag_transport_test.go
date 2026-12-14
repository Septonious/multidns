package core

import "testing"

func TestProgressWindowNeedsBothDirections(t *testing.T) {
	var p progressWindow
	for i := range 6 {
		p.delivered(96, 768, 0)
		if p.bound(64) != 64 {
			t.Fatal("read-only traffic curtailed")
		}
		p.delivered(384, 768, uint32(i+1))
	}
	for j := uint32(7); j <= 9; j++ {
		p.delivered(96, 768, j)
		if j < 9 && p.bound(64) != 64 {
			t.Fatal("isolated small response curtailed")
		}
	}
	if p.bound(64) != 2 || p.bound(1) != 1 {
		t.Fatal("excess read-ahead during sustained feedback")
	}
	p.delivered(96, 768, 9)
	if p.bound(64) != 64 {
		t.Fatal("read-only mode did not recover")
	}
	for j := uint32(10); j <= 12; j++ {
		p.delivered(96, 768, j)
	}
	p.delivered(384, 768, 13)
	if p.bound(64) != 64 {
		t.Fatal("substantial download must restore window")
	}
}

func TestTransportTimeline(t *testing.T) {
	c, err := NewClient(rev4TestProfile("127.0.0.1:53"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r := NewDiagnosticsRecorder(2)
	c.SetDiagnostics(false)
	r.RecordTransport(c)
	if len(r.ExportSamples(c)) != 0 {
		t.Fatal("sampled while disabled")
	}
	c.SetDiagnostics(true)
	c.bulkWrites = 3
	c.txHedges, c.txRetries, c.txPacingUS = 8, 3, 12500
	c.txWaits.Store(9)
	c.reorderWaits.Store(2)
	c.reorderWaitUS.Store(14500)
	c.health[c.groups[0].Resolvers[0]] = &ResolverHealth{TXLatePrimaries: 5, PacedQueries: 14}
	for i := range 12 {
		c.uploaded.Add(1)
		r.RecordTransport(c)
		if i == 0 {
			snapshots := r.ExportSamples(c)
			if len(snapshots) != 1 || len(snapshots[0].Transport) != 1 || r.Len() != 0 {
				t.Fatal("partial export changed recorder")
			}
		}
	}
	r.Record(c.StatsJSON())
	r.RecordTransport(c)
	v := r.ExportSamples(c)
	if len(v) != 2 || len(v[0].Transport) != 8 || len(v[1].Transport) != 1 {
		t.Fatal("incorrect sample counts")
	}
	first, last := v[0].Transport[0], v[1].Transport[0]
	if first.BulkWrites != 3 || first.TXLate != 5 || first.ReorderWaits != 2 || first.ReorderMS != 14.5 {
		t.Fatal("lost upload timing", first)
	}
	if first.TXHedges != 8 || first.TXRetries != 3 || first.TXPacingMS != 12.5 || first.TXPaced != 14 || first.TXWaits != 9 {
		t.Fatal("lost upload counters", first)
	}
	if first.Uploaded != 1 || last.Uploaded != 12 || first.SessionMS > last.SessionMS {
		t.Fatal(first, last)
	}
	r.Record(c.StatsJSON())
	r.RecordTransport(c)
	if len(r.ExportSamples(c)) != 2 || len(r.Samples()[0].Transport) != 8 {
		t.Fatal("retention bound or full history changed")
	}
}
