package whitebox

import "testing"

func TestParseOBJRestoresSheetCoordinatesAndPhysicalID(t *testing.T) {
	raw := []byte("g wall_12\n" +
		"v 1 2 3\nv 4 2 3\nv 1 5 3\n" +
		"f 1 2 3\n")
	faces, maxID, err := ParseOBJ(raw)
	if err != nil || maxID != 12 || len(faces) != 1 {
		t.Fatalf("ParseOBJ: max=%d faces=%#v err=%v", maxID, faces, err)
	}
	if faces[0].ID != 12 || faces[0].A != (Vec{1, -2, 3}) {
		t.Fatalf("identity or sheet coordinate lost: %#v", faces[0])
	}
}

func TestParseOBJRejectsFacesWithoutPhysicalIdentity(t *testing.T) {
	if _, _, err := ParseOBJ([]byte("v 0 0 0\nv 1 0 0\nv 0 1 0\nf 1 2 3\n")); err == nil {
		t.Fatal("accepted a face without a physical component ID")
	}
}
