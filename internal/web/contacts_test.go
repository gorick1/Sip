package web

import (
	"strings"
	"testing"
)

func TestParseVCards(t *testing.T) {
	vcf := "BEGIN:VCARD\r\nVERSION:3.0\r\nN:Smith;Jane;;;\r\nFN:Jane Smith\r\nORG:Acme;\r\nitem1.TEL;type=CELL;type=pref:+1 (555) 123-4567\r\nTEL;TYPE=HOME:555 765\r\n 4321\r\nPHOTO;ENCODING=b:AAAA\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:2.1\r\nN;CHARSET=UTF-8;ENCODING=QUOTED-PRINTABLE:M=C3=BCller;J=C3=BCrgen\r\nTEL;WORK:1234\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:3.0\r\nFN:No Number\r\nEND:VCARD\r\n" +
		"BEGIN:VCARD\r\nVERSION:3.0\r\nFN:<script>Evil\";$\r\nTEL:5550000\r\nEND:VCARD\r\n"
	cs := ParseVCards([]byte(vcf))
	if len(cs) != 3 {
		t.Fatalf("got %d: %+v", len(cs), cs)
	}
	if cs[0].Name != "Jane Smith" || cs[0].Company != "Acme" || len(cs[0].Numbers) != 2 ||
		cs[0].Numbers[0].Number != "+15551234567" || cs[0].Numbers[0].Label != "mobile" || cs[0].Numbers[1].Number != "5557654321" || cs[0].Numbers[1].Label != "home" {
		t.Fatalf("%+v", cs[0])
	}
	if cs[1].Name != "Jürgen Müller" || cs[1].Numbers[0].Label != "work" {
		t.Fatalf("%+v", cs[1])
	}
	if strings.ContainsAny(cs[2].Name, "<>\"$;") {
		t.Fatalf("unsafe name kept: %q", cs[2].Name)
	}
}

func TestParseCSV(t *testing.T) {
	cs, err := ParseContactsCSV([]byte("Name,Mobile,Home,Favorite\nGrandma,555-111-2222,,yes\n,5553334444,,\nNobody,,,\n"))
	if err != nil || len(cs) != 2 || cs[0].Name != "Grandma" || !cs[0].Favorite || cs[1].Name != "5553334444" {
		t.Fatalf("%v %+v", err, cs)
	}
	cs, _ = ParseContactsCSV([]byte("Bob,5551112222\n"))
	if len(cs) != 1 || cs[0].Name != "Bob" {
		t.Fatalf("%+v", cs)
	}
	if csvSafe("=cmd") != "'=cmd" {
		t.Fatal("csvSafe")
	}
}
