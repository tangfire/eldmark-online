package partywire

// The wire-side cost of the2 Hz status frame: encoding the compact JSON
// for a2- and a5-member party (the "five-member status assembly" of the
// night plan's benchmark list).

import "testing"

func benchStatus(n int) PartyStatus {
	members := make([]StatusMember, n)
	for i := range members {
		members[i] = StatusMember{
			Ref:     string(rune('a'+i)) + "_cr",
			HealthQ: 200 - i, Stamina: nil, Status: 0,
			X: float64(i), Y: 10.2, Z: -3.5,
			Zone: "inst-1", Online: true,
		}
	}
	return PartyStatus{Type: TypeStatus, PartyID: "3", Seq: "41", Members: members}
}

func BenchmarkStatusEncode2(b *testing.B) {
	msg := benchStatus(2)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Marshal(msg); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStatusEncode5(b *testing.B) {
	msg := benchStatus(5)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Marshal(msg); err != nil {
			b.Fatal(err)
		}
	}
}
