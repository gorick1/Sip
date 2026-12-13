package freepbx

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"strings"
)

// FixtureOpts shapes the made-up backup that tests and the browser suite use.
type FixtureOpts struct {
	Version string // FreePBX version in metadata.json; default 16.0.40.7
}

// Values the tests look for in what leaks. They are made up.
const (
	FixtureTrunkSecret = "FixtureTrunkSecret123"
	FixtureVMPin       = "482193"
)

// BuildFixture makes a small modern backup (a .tar.gz) of a made-up phone
// system: people, shared voicemail, a ring group, a page group, star codes,
// incoming and outgoing rules including an emergency rule and a rule that
// only some callers used, phone lines (one Telnyx, one without a password,
// one without a name), a phone book and a call menu. Numbers are 555 numbers
// and hosts end in example.invalid.
func BuildFixture(o FixtureOpts) []byte {
	if o.Version == "" {
		o.Version = "16.0.40.7"
	}
	j := func(v any) []byte { b, _ := json.Marshal(v); return b }
	type m = map[string]any
	module := func(configs any) []byte {
		return j(m{"configs": configs, "dirs": []any{}, "files": []any{}, "dependencies": []any{}, "garbage": []any{}})
	}
	users := []m{
		{"extension": "201", "name": "Office", "voicemail": "default"},
		{"extension": "202", "name": "Master Bedroom", "voicemail": "default"},
		{"extension": "203", "name": "Kitchen", "voicemail": "novm"},
		{"extension": "204", "name": "Guest Room", "voicemail": "default"},
		{"extension": "205", "name": "Dad's Phone (Main)", "voicemail": "default"},
		{"extension": "201", "name": "Office Again", "voicemail": "default"},
		{"extension": "", "name": "Ghost", "voicemail": "novm"},
	}
	pj := func(id string, kv ...string) []m {
		var out []m
		for i := 0; i+1 < len(kv); i += 2 {
			out = append(out, m{"id": id, "keyword": kv[i], "data": kv[i+1], "flags": 0})
		}
		return out
	}
	var tech []m
	tech = append(tech, pj("1", "sip_server", "sip.telnyx.com", "sip_server_port", "5060", "username", "fixtureuser1", "secret", FixtureTrunkSecret,
		"transport", "0.0.0.0-udp", "registration", "send", "from_domain", "sip.telnyx.com")...)
	tech = append(tech, pj("2", "sip_server", "sip.example.invalid", "sip_server_port", "5060", "username", "backupuser", "transport", "0.0.0.0-udp", "registration", "send")...)
	tech = append(tech, pj("3", "sip_server", "unnamed.example.invalid")...)
	core := m{
		"Users": m{"users": users},
		"Trunks": m{"trunks": []m{
			{"trunkid": "1", "name": "Telnyx", "tech": "pjsip", "outcid": "5550100", "disabled": "off"},
			{"trunkid": "2", "name": "Backup Line", "tech": "pjsip", "outcid": "", "disabled": "off"},
			{"trunkid": "3", "name": "", "tech": "pjsip", "disabled": "off"},
			{"trunkid": "4", "name": "Old Analog", "tech": "dahdi", "disabled": "on"},
		}, "techTables": m{"pjsip": tech}},
		"Routing": []m{
			{"name": "Emergency", "patterns": []m{{"match_pattern_prefix": "", "match_pattern_pass": "911", "match_cid": "", "prepend_digits": ""}, {"match_pattern_pass": "933"}}, "trunks": []string{"1"}},
			{"name": "Local", "patterns": []m{{"match_pattern_prefix": "9", "match_pattern_pass": "NXXNXXXXXX"}, {"match_pattern_prefix": "9", "match_pattern_pass": "1NXXNXXXXXX"}}, "trunks": []string{"1"}},
			{"name": "Only Some Callers", "patterns": []m{{"match_pattern_pass": "1900NXXXXXX", "match_cid": "5550123"}}, "trunks": []string{"1"}},
			{"name": "Mixed", "patterns": []m{{"match_pattern_pass": "1800NXXXXXX"}, {"match_pattern_pass": "NXXXXXX", "match_cid": "5550124"}}, "trunks": []string{"1"}},
			{"name": "Via Unnamed", "patterns": []m{{"match_pattern_pass": "011."}}, "trunks": []string{"3"}},
		},
		"Did": []m{
			{"extension": "+12025550100", "cidnum": "", "description": "Main number", "destination": "ext-group,700,1"},
			{"extension": "2025550101", "cidnum": "", "description": "Fax", "destination": "from-did-direct,203,1"},
			{"extension": "12025550100", "cidnum": "", "description": "Main again", "destination": "from-did-direct,201,1"},
			{"extension": "2025550102", "cidnum": "", "description": "Menu", "destination": "ivr-3,s,1"},
			{"extension": "2025550103", "cidnum": "5550199", "description": "One caller", "destination": "from-did-direct,202,1"},
			{"extension": "", "cidnum": "", "description": "Anything else", "destination": "ext-local,vmu201,1"},
		},
		"features": m{
			"myvoicemail": m{"featurename": "myvoicemail", "defaultcode": "*97", "customcode": "", "enabled": "1"},
			"dnd_toggle":  m{"featurename": "dnd_toggle", "defaultcode": "*76", "customcode": "*77", "enabled": "1"},
			"blindxfer":   m{"featurename": "blindxfer", "defaultcode": "##", "customcode": "", "enabled": "1"},
			"pickupexten": m{"featurename": "pickupexten", "defaultcode": "*8", "customcode": "", "enabled": "1"},
		},
	}
	voicemail := m{
		"mailboxData": m{
			"201": m{"voicemail_enable": "yes", "voicemail_vmpwd": FixtureVMPin, "voicemail_email": "office@example.invalid"},
			"202": m{"voicemail_enable": "yes", "voicemail_vmpwd": "7391", "voicemail_email": ""},
			"204": m{"voicemail_enable": "no", "voicemail_vmpwd": "", "voicemail_email": ""},
		},
		"voicemailConf": m{
			"general": m{"maxmsg": "100"},
			"default": m{
				"201": FixtureVMPin + ",Office,office@example.invalid",
				"300": m{"pwd": "5566", "name": "House", "email": "house@example.invalid"},
			},
		},
	}
	ring := m{"groups": []m{
		{"grpnum": "700", "description": "Everyone", "grplist": "201-202-203-5550177#", "strategy": "ringall", "grptime": "20", "postdest": "ext-local,vmu201,1"},
		{"grpnum": "701", "description": "Upstairs", "grplist": "202-204", "strategy": "ringall", "grptime": "15", "postdest": "app-blackhole,hangup,1"},
		{"grpnum": "", "description": "Nameless number", "grplist": "201"},
	}}
	paging := m{"data": []m{{"page_group": "600", "description": "House", "plist": []string{"201", "202", "203"}}}}
	contacts := m{"data": []m{
		{"displayname": "Alex Example", "fname": "Alex", "lname": "Example", "company": "Example Co",
			"numbers": []m{{"number": "5550111", "type": "cell"}, {"number": "5550112", "type": "work"}}},
		{"displayname": "No Number", "numbers": []m{}},
	}}
	ivr := m{"ivr_details": []m{{"id": 3, "name": "Main menu"}, {"id": 4, "name": "After hours"}}}
	tc := m{"timegroups": []m{{"id": 1, "name": "Weekdays"}}}
	meta := m{"version": "2.0", "pbx_version": o.Version, "modules": []m{{"module": "core", "version": "16.0.1"}, {"module": "framework", "version": o.Version}}}

	devices := "-- Fixture dump\n" +
		"CREATE TABLE `devices` (\n  `id` varchar(20) NOT NULL default '',\n  `tech` varchar(10) default NULL,\n  `dial` varchar(50) default NULL,\n  `devicetype` varchar(5) default NULL,\n  `user` varchar(50) default NULL,\n  `description` varchar(50) default NULL,\n  `emergency_cid` varchar(100) default NULL,\n  PRIMARY KEY (`id`)\n) ENGINE=MyISAM;\n" +
		"INSERT INTO `devices` VALUES ('201','pjsip','PJSIP/201','fixed','201','Office',NULL),('206','pjsip','PJSIP/206','fixed','206','Garage Phone',NULL);\n" +
		"CREATE TABLE `sip` (`id` varchar(20) NOT NULL, `keyword` varchar(30) NOT NULL, `data` varchar(255) NOT NULL, `flags` int(1) NOT NULL);\n" +
		"INSERT INTO `sip` VALUES ('201','secret','NotKeptPhoneSecret1',2),('201','context','from-internal',3);\n"
	return tarGz([]entry{
		{"metadata.json", j(meta)},
		{"modulejson/Core.json", module(core)},
		{"modulejson/Voicemail.json", module(voicemail)},
		{"modulejson/Ringgroups.json", module(ring)},
		{"modulejson/Paging.json", module(paging)},
		{"modulejson/Contactmanager.json", module(contacts)},
		{"modulejson/Ivr.json", module(ivr)},
		{"modulejson/Timeconditions.json", module(tc)},
		{"files/tmp/abc123/Devices_dump/Devices.sql", []byte(devices)},
	})
}

type entry struct {
	name string
	data []byte
}

func tarGz(es []entry) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.data)), Typeflag: tar.TypeReg})
		tw.Write(e.data)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// BuildLegacyFixture makes a small older-style backup: one SQL dump and no
// metadata.json.
func BuildLegacyFixture() []byte {
	var b strings.Builder
	b.WriteString("-- Fixture dump of an older FreePBX\n/*!40101 SET NAMES utf8 */;\n")
	b.WriteString("CREATE TABLE `admin` (`variable` varchar(20) NOT NULL, `value` varchar(80) NOT NULL);\nINSERT INTO `admin` VALUES ('version','2.11.0.7');\n")
	// devices come before users in the dump on purpose: the users rows still win.
	b.WriteString("CREATE TABLE `devices` (`id` varchar(20) NOT NULL, `tech` varchar(10), `dial` varchar(50), `devicetype` varchar(5), `user` varchar(50), `description` varchar(50));\n")
	b.WriteString("INSERT INTO `devices` VALUES ('201','sip','SIP/201','fixed','201','Office Phone'),('204','sip','SIP/204','fixed','204','Spare Phone');\n")
	b.WriteString("CREATE TABLE `users` (\n  `extension` varchar(20) NOT NULL default '',\n  `password` varchar(20) default NULL,\n  `name` varchar(50) default NULL,\n  `voicemail` varchar(50) default NULL\n);\n")
	b.WriteString("INSERT INTO `users` VALUES ('201','x','Office','default'),('202','x','Master Bedroom','novm'),('203','x','It''s a; Kitchen','default');\n")
	b.WriteString("CREATE TABLE `ringgroups` (`grpnum` varchar(20) NOT NULL, `strategy` varchar(50) NOT NULL, `grptime` smallint(6) NOT NULL, `grplist` varchar(255) NOT NULL, `postdest` varchar(255), `description` varchar(35) NOT NULL);\n")
	b.WriteString("INSERT INTO `ringgroups` VALUES ('700','ringall',20,'201-202','ext-local,vmu201,1','Everyone');\n")
	b.WriteString("CREATE TABLE `incoming` (`cidnum` varchar(20) default NULL, `extension` varchar(50) default NULL, `destination` varchar(50) default NULL, `description` varchar(35) default NULL);\n")
	b.WriteString("INSERT INTO `incoming` VALUES ('','5550100','ext-group,700,1','Main');\n")
	b.WriteString("CREATE TABLE `trunks` (`trunkid` int(11) NOT NULL, `tech` varchar(20) NOT NULL, `channelid` varchar(255) NOT NULL, `name` varchar(50) NOT NULL, `outcid` varchar(50) NOT NULL, `disabled` varchar(4) NOT NULL);\n")
	b.WriteString("INSERT INTO `trunks` VALUES (1,'sip','legacyline','Legacy Line','5550100','off');\n")
	b.WriteString("CREATE TABLE `sip` (`id` varchar(20) NOT NULL, `keyword` varchar(30) NOT NULL, `data` varchar(255) NOT NULL, `flags` int(1) NOT NULL);\n")
	b.WriteString("INSERT INTO `sip` VALUES ('tr-peer-1','host','sip.example.invalid',0),('tr-peer-1','username','legacyuser',1),('tr-peer-1','secret','LegacySecretValue1',2),('201','secret','NotKeptPhoneSecret1',3);\n")
	b.WriteString("CREATE TABLE `outbound_routes` (`route_id` int(11) NOT NULL, `name` varchar(40), `outcid` varchar(40));\nINSERT INTO `outbound_routes` VALUES (1,'Local','');\n")
	b.WriteString("CREATE TABLE `outbound_route_patterns` (`route_id` int(11) NOT NULL, `match_pattern_prefix` varchar(60) NOT NULL, `match_pattern_pass` varchar(60) NOT NULL, `match_cid` varchar(60) NOT NULL, `prepend_digits` varchar(100) NOT NULL);\n")
	b.WriteString("INSERT INTO `outbound_route_patterns` VALUES (1,'9','NXXNXXXXXX','','');\n")
	b.WriteString("CREATE TABLE `outbound_route_trunks` (`route_id` int(11) NOT NULL, `trunk_id` int(11) NOT NULL, `seq` int(11) NOT NULL);\nINSERT INTO `outbound_route_trunks` VALUES (1,1,0);\n")
	b.WriteString("CREATE TABLE `ivr_details` (`id` int(11) NOT NULL);\nINSERT INTO `ivr_details` VALUES (1),(2);\n")
	b.WriteString(fmt.Sprintf("CREATE TABLE `cdr` (`calldate` datetime);\nINSERT INTO `cdr` VALUES %s;\n", strings.Repeat("('2020-01-01 00:00:00'),", 50)+"('2020-01-02 00:00:00')"))
	return tarGz([]entry{{"mysql-20150101-000000.sql", []byte(b.String())}})
}
