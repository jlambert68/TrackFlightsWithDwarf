package adsb

import "testing"

func TestDecodeCallsign(t *testing.T) {
	m, err := DecodeLine("*8D4840D6202CC371C32CE0576098;")
	if err != nil {
		t.Fatal(err)
	}
	if m.ICAO != "4840D6" || m.Callsign != "KLM1023" {
		t.Fatalf("unexpected message: %+v", m)
	}
}

func TestDecodeAltitude(t *testing.T) {
	m, err := DecodeLine("8D40621D58C382D690C8AC2863A7")
	if err != nil {
		t.Fatal(err)
	}
	if m.AltitudeFeet == nil || *m.AltitudeFeet != 38000 {
		t.Fatalf("unexpected altitude: %+v", m.AltitudeFeet)
	}
}

func TestRejectsBadCRC(t *testing.T) {
	_, err := DecodeLine("8D4840D6202CC371C32CE0576099")
	if err == nil {
		t.Fatal("expected CRC error")
	}
}

func TestAltitudeDelta(t *testing.T) {
	m, err := DecodeLine("8D485020994409940838175B284F")
	if err != nil || m.HeightDeltaFeet == nil || *m.HeightDeltaFeet != 550 {
		t.Fatal(m, err)
	}
	for _, raw := range []byte{0x81, 0x82, 0, 127} {
		frame := make([]byte, 14)
		frame[4], frame[10] = 0x99, raw
		var msg Message
		decodeVelocity(frame, &msg)
		if raw == 0 || raw == 127 {
			if msg.HeightDeltaFeet != nil {
				t.Fatal(raw)
			}
		} else if msg.HeightDeltaFeet == nil || *msg.HeightDeltaFeet != -25*int(raw-0x81) {
			t.Fatal(raw)
		}
	}
}
