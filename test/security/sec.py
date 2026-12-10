#!/usr/bin/env python3
"""SipDeck security test suite. Run against a TEST install (it creates and
deletes items, and deliberately triggers the login lockout at the end).

  SIPDECK_HOST=127.0.0.1 SIPDECK_PORT=8443 SIPDECK_USER=admin SIPDECK_PASS='...' \
  SIPDECK_CA=/var/lib/sipdeck/tls/ca.pem SIPDECK_PROV=http://127.0.0.1:8088 python3 test/security/sec.py
"""
import json, ssl, http.client, sys, re, time, uuid, os
HOST=os.environ.get("SIPDECK_HOST","127.0.0.1"); PORT=int(os.environ.get("SIPDECK_PORT","8443"))
USER=os.environ.get("SIPDECK_USER","admin"); PASS=os.environ["SIPDECK_PASS"]
REPO=os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
ASTDIR=os.environ.get("SIPDECK_ASTERISK_DIR","/etc/asterisk")
ctx = ssl.create_default_context(cafile=os.environ.get("SIPDECK_CA","/var/lib/sipdeck/tls/ca.pem"))
ctx.check_hostname = False
cookie=None; csrf=None
def req(method, path, body=None, headers=None, raw=False, ctype="application/json", origin=True, csrf_on=True, ck=True):
    global cookie
    c = http.client.HTTPSConnection(HOST, PORT, context=ctx, timeout=30)
    h = dict(headers or {})
    if cookie and ck: h["Cookie"] = cookie
    if csrf and csrf_on and method != "GET": h.setdefault("X-CSRF-Token", csrf)
    if origin and method != "GET": h.setdefault("Origin", "https://%s:%d" % (HOST, PORT))
    data=None
    if body is not None:
        data = body if raw else json.dumps(body).encode(); h["Content-Type"]=ctype
    c.request(method, path if path.startswith("/") else "/api/"+path, data, h)
    r=c.getresponse(); out=r.read()
    try: j=json.loads(out)
    except Exception: j=out
    return r.status, j, r
fails=0
def check(cond,msg):
    global fails
    print(("PASS " if cond else "FAIL ")+msg)
    if not cond: fails+=1

src="".join(open(os.path.join(REPO,"internal/web",f)).read() for f in os.listdir(os.path.join(REPO,"internal/web")) if f.endswith(".go") and not f.endswith("_test.go"))
routes=[m.split(" ",1) for m in sorted(set(re.findall(r'HandleFunc\("([A-Z]+ /api/[^"]+)"',src)))]
for n in re.findall(r'crud\[store\.\w+\]\(s, "([a-z]+)"',src):
    routes += [["GET","/api/"+n],["POST","/api/"+n],["PUT","/api/"+n+"/{id}"],["DELETE","/api/"+n+"/{id}"]]
public={"/api/session","/api/login","/api/login/totp","/api/setup","/api/invite/check","/api/invite/password"}
def fill(p): return re.sub(r"\{[a-z]+\}", lambda m: {"{ext}":"100","{folder}":"INBOX"}.get(m.group(0),"0123456789abcdef"), p)

print("== 1. every API route requires a session")
bad=[]
for m,p in routes:
    if p in public: continue
    st,_,_=req(m,fill(p),{} if m in("POST","PUT") else None)
    if st!=401: bad.append((m,p,st))
check(not bad, "%d routes return 401 without a session %s"%(len([r for r in routes if r[1] not in public]), bad))

st,j,r=req("POST","login",{"username":USER,"password":PASS})
cookie=r.getheader("Set-Cookie").split(";")[0]; csrf=j["csrf"]; sc=r.getheader("Set-Cookie")
check(all(x in sc for x in ["__Host-","HttpOnly","Secure","SameSite=Strict","Path=/"]) and "Domain" not in sc, "session cookie flags: "+sc.split(";",1)[1].strip())

print("== 2. every state-changing route needs the CSRF token and same origin")
bad=[]; bad2=[]
for m,p in routes:
    if m=="GET" or p in public: continue
    st,_,_=req(m,fill(p),{},csrf_on=False)
    if st!=403: bad.append((m,p,st))
    st,_,_=req(m,fill(p),{},headers={"Origin":"https://evil.example"})
    if st!=403: bad2.append((m,p,st))
check(not bad, "no CSRF token -> 403 on all %d mutating routes %s"%(len([r for r in routes if r[0]!="GET" and r[1] not in public]),bad))
check(not bad2, "foreign Origin -> 403 on all mutating routes %s"%bad2)
bad3=[]
for m,p in routes:
    if p in public and m=="POST" and p not in ("/api/login","/api/setup"):
        st,_,_=req(m,fill(p),{"token":"x"*30},headers={"Origin":"https://evil.example"})
        if st!=403: bad3.append((p,st))
check(not bad3, "public sign-in endpoints refuse foreign Origin %s"%bad3)
st,_,_=req("POST","invite/check",{"token":"A"*43})
check(st in (404,429), "unknown invite token -> 404 (%d)"%st)
st,_,_=req("POST","login",{"username":USER,"password":"x"},headers={"Origin":"https://evil.example"})
check(st==403, "login from a foreign origin refused (login CSRF)")

print("== 3. path traversal / bad ids")
for p in ["media/..%2f..%2f..%2fetc%2fpasswd/audio","media/../../etc/passwd/audio","voicemail/100/INBOX/..%2f..%2f..%2fetc%2fpasswd",
          "voicemail/100/..%2fINBOX/msg0000","voicemail/..%2f..%2f/INBOX/msg0000","voicemail/100/INBOX/msg0000.wav%00.txt",
          "tts/preview/..%2f..%2fstate","tts/preview/0123456789abcdef","/..%2f..%2fetc%2fpasswd","/%2e%2e/%2e%2e/etc/passwd",
          "/app.js/..%2f..%2fstate.json","media/0123456789abcdeg/audio"]:
    st,j,_=req("GET",p)
    leaked = isinstance(j,bytes) and (b"root:" in j or b"password_hash" in j or b"argon2" in j)
    check(st in (400,403,404,301,307) and not leaked, "GET %s -> %d"%(p,st))
st,j,_=req("DELETE","voicemail/100/INBOX/..%2f..%2f..%2fetc")
check(st in (400,404), "DELETE traversal on voicemail -> %d"%st)

print("== 4. config / dialplan injection via every text field")
payloads=["x\n[evil]\ntype=endpoint","x\rcontext=evil","a;b","${SHELL(id)}","$[1+1]","x y","x)\nexten => _X.,1,System(id)","\x00null","x,Dial(PJSIP/1@evil)","<script>alert(1)</script>"]
targets=[("extensions",{"number":"150","name":None}),("ringgroups",{"number":"650","name":None,"members":[]}),
         ("featurecodes",{"code":"*77","name":None,"enabled":True,"dest":{"type":"hangup"}}),
         ("characters",{"name":None}),("menus",{"name":None,"options":[]}),("keyprofiles",{"name":None,"keys":[]}),
         ("trunks",{"name":"T","kind":"generic","host":None,"enabled":True}),("trunks",{"name":"T","kind":"generic","host":"10.1.1.1","username":None,"secret":"abc","enabled":True}),
         ("trunks",{"name":"T","kind":"generic","host":"10.1.1.1","caller_id_num":None,"enabled":True}),
         ("outbound",{"name":"R","patterns":[None],"trunks":[]}),("inbound",{"name":"I","did":None,"dest":{"type":"hangup"}})]
accepted=[]
for path,tmpl in targets:
    for pl in payloads:
        body={k:(pl if v is None else v) for k,v in tmpl.items()}
        if "patterns" in body: body["patterns"]=[pl]
        st,j,_=req("POST",path,body)
        if st in (200,201):
            accepted.append((path,repr(pl)))
            req("DELETE","%s/%s"%(path,j["id"]))
xss_only=[a for a in accepted if "<script>" not in a[1]]
check(not xss_only, "injection payloads rejected in every field (accepted: %s)"%accepted)
for setting,val in [("external_address","1.2.3.4\nfoo=bar"),("pbx_host","a b"),("language","en\n[x]"),("vm_from_email","a@b.c\nX: y"),
                    ("ha_webhook_url","file:///etc/passwd"),("ha_webhook_url","javascript:alert(1)"),("ha_webhook_url","http://user:pw@host/\nx"),("local_nets",["1.2.3.4/8\n"])]:
    s0=req("GET","settings")[1]; s1=dict(s0); s1[setting]=val
    st,_,_=req("PUT","settings",s1)
    check(st==422, "settings.%s=%r rejected (%d)"%(setting,val,st))
for k,v in [("piper_host","127.0.0.1;rm -rf /"),("piper_host","a\nb"),("default_voice","piper:../../x"),("openai_key","sk-abc\r\nX-Evil: 1"),("whisper_port",70000)]:
    s0=req("GET","speech")[1]; s1=dict(s0); s1[k]=v
    st,_,_=req("PUT","speech",s1); check(st==422,"speech.%s=%r rejected (%d)"%(k,v,st))
conf="".join(open(os.path.join(ASTDIR,f)).read() for f in ("sipdeck_pjsip.conf","sipdeck_extensions.conf") if os.access(os.path.join(ASTDIR,f),os.R_OK))
check("[evil]" not in conf and "System(" not in conf and "SHELL" not in conf, "no payload reached Asterisk config files")

print("== 5. uploads that try to trick ffmpeg")
def upload(name, data, ct="audio/mpeg"):
    b=uuid.uuid4().hex
    body=b"--"+b.encode()+b'\r\nContent-Disposition: form-data; name="file"; filename="'+name.encode()+b'"\r\nContent-Type: '+ct.encode()+b"\r\n\r\n"+data+b"\r\n--"+b.encode()+b"--\r\n"
    return req("POST","media?category=moh",body,raw=True,ctype="multipart/form-data; boundary="+b)
hls=b"#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:10.0,\nfile:///etc/passwd\n#EXT-X-ENDLIST\n"
for name,data in [("song.mp3",hls),("song.m3u8",hls),("x.wav",b"ffconcat version 1.0\nfile /etc/passwd\n"),("../../evil.mp3",b"ID3"+b"\x00"*200),
                  ("big.mp3",b"\xff\xfb"+b"\x00"*(51<<20))]:
    st,j,_=upload(name,data)
    check(st in (400,413,422), "upload %s (%d bytes) refused -> %d %s"%(name,len(data),st,(j.get("error") if isinstance(j,dict) else "")[:60]))
st,j,_=upload("../../../tmp/pwn.mp3",open(os.path.join(REPO,"test/security/tone.mp3"),"rb").read())
ok = st==201 and "/" not in j[0]["name"] and not os.path.exists("/tmp/pwn.mp3")
check(ok, "filename with ../ is stored under a random id, not a path (%d)"%st)
if st==201: req("DELETE","media/"+j[0]["id"])

print("== 5b. pictures, Home Assistant buttons, page groups")
def upload_pic(name, data, ct="image/png"):
    b=uuid.uuid4().hex
    body=b"--"+b.encode()+b'\r\nContent-Disposition: form-data; name="file"; filename="'+name.encode()+b'"\r\nContent-Type: '+ct.encode()+b"\r\n\r\n"+data+b"\r\n--"+b.encode()+b"--\r\n"
    return req("POST","pictures",body,raw=True,ctype="multipart/form-data; boundary="+b)
# a PNG header claiming 60000x60000 pixels (decompression bomb)
import struct, zlib
ihdr=struct.pack(">IIBBBBB",60000,60000,8,2,0,0,0)
bomb=b"\x89PNG\r\n\x1a\n"+struct.pack(">I",13)+b"IHDR"+ihdr+struct.pack(">I",zlib.crc32(b"IHDR"+ihdr)&0xffffffff)
for name,data,ct in [("x.svg",b'<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>',"image/svg+xml"),("x.png",b"GIF89a"+b"\x00"*100,"image/png"),
                     ("bomb.png",bomb,"image/png"),("x.html",b"<script>alert(1)</script>","text/html")]:
    st,j,_=upload_pic(name,data,ct)
    check(st in (400,413,422), "picture %s refused -> %d"%(name,st))
st,j,_=req("POST","haactions",{"name":"T","code":"","webhook_id":"http://ha.local:8123/api/webhook/abc_123?x=1&y=2","service":"","entity_id":""})
check(st==201 and j.get("webhook_id")=="abc_123", "pasted webhook URL reduced to its id (query dropped) -> %s"%(j.get("webhook_id") if isinstance(j,dict) else st))
if st==201: req("DELETE","haactions/"+j["id"])
for wid in ["a\nb","../../x","x y","a&y=2","a"*200]:
    st,j,_=req("POST","haactions",{"name":"T","code":"","webhook_id":wid,"service":"","entity_id":""})
    check(st==422, "webhook id %r refused -> %d"%(wid[:20],st))
for svc,ent in [("light.x\n- action: lock.unlock",""),("light.turn_off","light.k\nfoo: bar"),("light.turn_off","light.k,{{ evil }}")]:
    st,j,_=req("POST","haactions",{"name":"T","code":"","webhook_id":"","service":svc,"entity_id":ent})
    check(st==422, "Home Assistant action/entity injection refused -> %d"%st)
st,j,_=req("POST","haactions",{"name":"T","code":"*9,1","webhook_id":"","service":"","entity_id":""})
check(st==422, "button code with dialplan characters refused -> %d"%st)
st,j,_=req("POST","pagegroups",{"name":"X","number":"80)","members":[]})
check(st==422, "page group number injection refused -> %d"%st)
st,j,_=req("PUT","settings",{**req("GET","settings")[1],"ha_url":"http://ha.local:8123/api/x?y"})
check(st==422, "Home Assistant address with a path refused -> %d"%st)
st,j,_=req("GET","settings")
check(isinstance(j,dict) and j.get("ha_token","") in ("","•"*8), "Home Assistant token never sent back to the browser")

print("== 5c. contacts, spam screening, follow-me, iPhone links, phonebook")
vcf=b'BEGIN:VCARD\r\nVERSION:3.0\r\nFN:<img src=x onerror=alert(1)>"; $(reboot)\r\nTEL;TYPE=CELL:+1 (555) 010-9999\r\nEND:VCARD\r\nBEGIN:VCARD\r\nVERSION:3.0\r\nFN:=HYPERLINK("http://x")\r\nTEL:5550109998\r\nEND:VCARD\r\n'
st,j,_=req("POST","contacts/import",vcf,raw=True,ctype="text/vcard")
check(st==200, "vCard import accepted -> %d"%st)
st,cs,_=req("GET","contacts")
mine=[c for c in cs if any(n["number"].endswith(("5550109999","5550109998")) for n in c.get("numbers",[]))] if isinstance(cs,list) else []
check(len(mine)==2 and all(not re.search(r'[<>"\;$]',c["name"]) for c in mine), "imported names stripped of markup/shell characters: %s"%[c["name"] for c in mine])
st,csv,_=req("GET","contacts/export?format=csv")
check(isinstance(csv,bytes) and b"\n=HYPERLINK" not in csv and b",=HYPERLINK" not in csv, "CSV export defuses spreadsheet formulas")
for c in mine: req("DELETE","contacts/"+c["id"])
for num in ["1900)\nexten => s,1,System(id)","*","12345678901234567890123","555abc","1900**"]:
    st,_,_=req("POST","screenlist",{"number":num,"label":"x","kind":"block"})
    check(st==422, "screen list number %r refused -> %d"%(num[:16],st))
st,scr,_=req("GET","screening")
st,_,_=req("PUT","screening",{**scr,"challenge_media":"../../../etc/passwd"})
check(st==422, "challenge greeting path traversal refused -> %d"%st)
st,_,_=req("PUT","screening",{**scr,"block_action":"System(reboot)"})
check(st==422, "unknown block action refused -> %d"%st)
st,exts,_=req("GET","extensions")
if isinstance(exts,list) and exts:
    eid=exts[0]["id"]
    base={"numbers":[],"mode":"after","desk_seconds":15,"cell_seconds":25,"confirm":True,"show_caller":False}
    for nums in [["5551112222&PJSIP/evil"],["555)1112222"],["5551112222","5551112223","5551112224","5551112225"]]:
        st,_,_=req("PUT","extensions/%s/followme"%eid,{"config":{**base,"numbers":nums}})
        check(st==422, "follow-me numbers %r refused -> %d"%(nums[0][:18],st))
    for h in ["evil.com/x","a b","x\r\nHost: y","-oProxyCommand=x"]:
        st,_,_=req("POST","extensions/%s/mobile"%eid,{"host":h,"transport":"udp"})
        check(st in (400,422), "iPhone app server %r refused -> %d"%(h[:16],st))
    st,j,_=req("POST","extensions/%s/mobile"%eid,{"host":"","transport":"udp"})
    check(st==200 and str(j.get("qr","")).startswith("data:image/png;base64,"), "iPhone app QR code issued -> %d"%st)
    prov=re.sub(r"^https?://","",os.environ.get("SIPDECK_PROV","")).rstrip("/")
    if st==200 and prov:
        path=re.sub(r"^https?://[^/]+","",j["link"])
        def pget(pth):
            c=http.client.HTTPConnection(*prov.split(":"),timeout=10); c.request("GET",pth); r=c.getresponse(); return r.status, r.read()
        s1,b1=pget(path); s2,_=pget(path)
        check(s1==200 and b"auth_info_0" in b1 and s2==404, "one-time iPhone link works once, then is gone -> %d, %d"%(s1,s2))
        t0=time.time(); misses=[pget("/m/"+uuid.uuid4().hex)[0] for _ in range(4)]
        check(all(x==404 for x in misses) and time.time()-t0>=1.5, "guessed iPhone links refused and slowed down: %s"%misses)
        s3,_=pget("/pb/"+"0"*24+"/yealink.xml")
        check(s3 in (403,404), "phonebook with a wrong key refused -> %d"%s3)
        s4,_=pget("/pb/../../etc/passwd")
        check(s4 in (400,401,403,404), "phonebook path traversal refused -> %d"%s4)
    else:
        print("SKIP one-time link checks (set SIPDECK_PROV=http://host:8088)")

print("== 5d. doorbells")
st,exts,_=req("GET","extensions")
if isinstance(exts,list) and exts:
    ring={"type":"extension","target":exts[0]["id"],"number":""}
    base={"name":"Sec Door","number":"197","host":"192.0.2.77","rtsp_port":554,"username":"admin","password":"door-secret-1","stream_path":"h264Preview_01_sub",
          "talk":True,"ring":ring,"ring_seconds":30,"visitor_entity":"","unlock_entity":"","unlock_key":"#"}
    st,d,_=req("POST","doorbells",base)
    check(st==201 and d.get("password")=="••••••••" and len(d.get("hook_key",""))==32, "doorbell created; password masked -> %d"%st)
    st,lst,_=req("GET","doorbells")
    check(isinstance(lst,list) and all(x.get("password") in ("","••••••••") for x in lst) and b"door-secret-1" not in json.dumps(lst).encode(), "doorbell password never sent back")
    st,d2,_=req("POST","doorbells",{**base,"number":"196","hook_key":"A"*32})
    check(st==201 and d2.get("hook_key")!="A"*32, "webhook key can't be chosen by the client")
    if st==201: req("DELETE","doorbells/"+d2["id"])
    for k,v,what in [("host","192.0.2.1;id","address"),("host","x\r\nHost: y","address"),("stream_path","../../etc/passwd","path traversal"),
                     ("stream_path","a b","stream path"),("username","a\"b","username"),("password","a b\nc","password"),("name","Door),System(id","name"),
                     ("number","1)9","number"),("unlock_entity","shell_command.rm","unlock entity"),("visitor_entity","x\ny","sensor"),
                     ("unlock_key","1#","unlock key"),("rtsp_port",70000,"port")]:
        st,_,_=req("POST","doorbells",{**base,"number":"195",k:v})
        check(st==422, "doorbell %s injection refused (%r) -> %d"%(what,str(v)[:16],st))
    st,_,_=req("POST","doorbells",{**base,"number":"195","ring":{"type":"trunk","target":"","number":"5551234"}})
    check(st==422, "doorbell can't be pointed at a trunk (toll fraud) -> %d"%st)
    if isinstance(d,dict) and d.get("id"):
        prov=re.sub(r"^https?://","",os.environ.get("SIPDECK_PROV","")).rstrip("/")
        if prov:
            def ppost(pth):
                c=http.client.HTTPConnection(*prov.split(":"),timeout=10); c.request("POST",pth); r=c.getresponse(); r.read(); return r.status
            t0=time.time(); misses=[ppost("/hooks/door/"+uuid.uuid4().hex) for _ in range(3)]
            check(all(x==404 for x in misses) and time.time()-t0>=1.2, "guessed doorbell webhooks refused and slowed down: %s"%misses)
            check(ppost("/hooks/door/../../x") in (400,403,404,405), "doorbell webhook path traversal refused")
        st,_,_=req("GET","doorbells/%s/snapshot"%d["id"],ck=False)
        check(st==401, "doorbell picture needs a session -> %d"%st)
        st,_,_=req("GET","doorbells/%s/live"%d["id"],ck=False)
        check(st==401, "doorbell live video needs a session -> %d"%st)
        if prov:
            def pget(pth):
                c=http.client.HTTPConnection(*prov.split(":"),timeout=15); c.request("GET",pth); r=c.getresponse(); r.read(); return r.status
            check(pget("/door/pic/"+uuid.uuid4().hex+".jpg")==404, "unknown ring picture address refused")
            check(pget("/door/pic/"+d["hook_key"]+".jpg")==404, "webhook key is not a picture address")
            t0=time.time(); st=pget("/door/video/"+uuid.uuid4().hex+".mjpg")
            check(st==404 and time.time()-t0>=0.4, "guessed doorbell video address refused and slowed down -> %d"%st)
            check(pget("/door/video/"+d["hook_key"]+".mjpg")==404, "webhook key doesn't open the video")
            check(pget("/door/video/..%2F..%2Fstate.mjpg") in (400,404), "video path traversal refused")
        req("DELETE","doorbells/"+d["id"])

print("== 5e. doorbell visit log")
for m,pth in [("GET","visits"),("GET","visits/0123456789abcdef"),("GET","visits/0123456789abcdef/snapshot"),("DELETE","visits/0123456789abcdef"),("DELETE","visits")]:
    st,_,_=req(m,pth,ck=False)
    check(st==401, "visit log %s %s needs a session -> %d"%(m,pth,st))
st,_,_=req("DELETE","visits",csrf_on=False)
check(st==403, "clearing the visit log needs the CSRF token -> %d"%st)
st,_,_=req("GET","visits?door=../../etc")
check(st==400, "visit filter rejects a bad doorbell id -> %d"%st)
st,v,_=req("GET","visits?limit=999999")
check(st==200 and isinstance(v,list) and len(v)<=200, "visit list is capped -> %d"%st)
for bad in ["..%2F..%2Fstate", "0123456789ABCDEF", "0123456789abcdef.json", "%2e%2e"]:
    st,_,_=req("GET","visits/%s/snapshot"%bad)
    check(st in (400,404), "visit snapshot id %r refused -> %d"%(bad,st))

print("== 5f. call history and live calls")
st,_,_=req("DELETE","calls",csrf_on=False)
check(st==403, "clearing call history needs the CSRF token -> %d"%st)
for q in ["dir=sideways","disp=%3Cscript%3E","ext=../../x","since=yesterday","offset=-1","q="+"a"*200]:
    st,_,_=req("GET","calls?"+q)
    check(st==400, "call filter %r refused -> %d"%(q[:30],st))
st,v,_=req("GET","calls?limit=999999")
check(st==200 and isinstance(v,dict) and len(v.get("calls",[]))<=500, "call list is capped -> %d"%st)
st,body,r=req("GET","calls.csv")
check(st==200 and (r.getheader("Content-Type") or "").startswith("text/csv") and "attachment" in (r.getheader("Content-Disposition") or ""), "CSV export downloads as an attachment -> %d"%st)
for ch in ["PJSIP/101-00000001\r\nAction: Originate", "SIP/101-1", "DAHDI/1-1", "PJSIP/../../x", "Local/a;3", ""]:
    st,_,_=req("POST","live/hangup",{"channel":ch})
    check(st in (400,404), "hangup channel %r refused -> %d"%(ch[:30],st))
st,_,_=req("POST","live/hangup",{"channel":"PJSIP/101-00000001"},csrf_on=False)
check(st==403, "hangup needs the CSRF token -> %d"%st)
for to in ["10a","1\r\nx","","1"*30,"${SHELL}"]:
    st,_,_=req("POST","live/transfer",{"channel":"PJSIP/101-00000001","to":to})
    check(st in (400,404), "transfer target %r refused -> %d"%(to[:20],st))
st,_,_=req("POST","live/transfer",{"channel":"PJSIP/101-00000001","to":"102","extra":1})
check(st==400, "transfer rejects unknown fields -> %d"%st)

print("== 5g. versions and backups")
for bad in ["..%2F..%2Fstate", "0000000000000000-zzzzzz", "1"*16+"-abcdef/../x", "%2e%2e"]:
    # 307: Go's router redirects a path with ../ to its cleaned form, which then 404s.
    st,_,_=req("GET","versions/"+bad)
    check(st in (307,400,404), "version id %r refused -> %d"%(bad[:24],st))
    st,_,_=req("POST","versions/"+bad+"/restore",{"apply":False})
    check(st in (307,400,404), "roll back to %r refused -> %d"%(bad[:24],st))
st,_,_=req("POST","versions/0000000000000000-abcdef/restore",{"apply":False},csrf_on=False)
check(st==403, "roll-back needs the CSRF token -> %d"%st)
for bad in ["..%2Fstate.json", "%2e%2e%2fstate.json", "state.json", "backup-passphrase", "sipdeck-20261209-101450.sdbackup%2F..%2F..%2Fstate.json", "last.json"]:
    st,_,_=req("GET","backups/files/"+bad)
    check(st in (400,404), "backup file %r refused -> %d"%(bad[:30],st))
st,_,_=req("PUT","backups/passphrase",{"passphrase":"short"})
check(st==422, "short backup passphrase refused -> %d"%st)
st,_,_=req("PUT","backups/passphrase",{"passphrase":"long enough\nwith a newline"})
check(st==422, "passphrase with a line break refused -> %d"%st)
st,_,_=req("PUT","backups/passphrase",{"passphrase":"long enough passphrase"},csrf_on=False)
check(st==403, "setting the passphrase needs the CSRF token -> %d"%st)
st,_,_=req("POST","backups/download",{"passphrase":"short","voicemail":False})
check(st==422, "download with a short passphrase refused -> %d"%st)
for cfg in [{"enabled":False,"hour":99,"keep":7,"copy_dir":"","voicemail":True},{"enabled":False,"hour":3,"keep":0,"copy_dir":"","voicemail":True},
            {"enabled":False,"hour":3,"keep":7,"copy_dir":"relative/dir","voicemail":True},{"enabled":False,"hour":3,"keep":7,"copy_dir":"/mnt/../etc","voicemail":True}]:
    st,_,_=req("PUT","backups/settings",cfg)
    check(st==422, "backup settings %s refused -> %d"%({k:cfg[k] for k in ("hour","keep","copy_dir")},st))
st,j,_=req("POST","backups/restore",b"definitely not a backup",raw=True,ctype="application/octet-stream",headers={"X-Backup-Passphrase":"whatever passphrase"})
check(st==422 and "isn't a SipDeck backup" in str(j), "restore of a random file refused -> %d"%st)
st,_,_=req("POST","backups/restore",b"SDBACKv1"+b"\0"*16+b"x"*100,raw=True,ctype="application/octet-stream",headers={"X-Backup-Passphrase":"whatever passphrase"})
check(st==422, "restore of a forged header refused -> %d"%st)
st,_,_=req("POST","backups/restore",b"SDBACKv1",raw=True,ctype="application/octet-stream")
check(st==422, "restore without a passphrase refused -> %d"%st)
st,_,_=req("POST","backups/restore",b"x",raw=True,ctype="application/octet-stream",headers={"X-Backup-Passphrase":"whatever passphrase"},csrf_on=False)
check(st==403, "restore upload needs the CSRF token -> %d"%st)
st,_,_=req("POST","backups/restore/notatoken",{"accounts":True,"apply":False})
check(st==404, "restore with a made-up token refused -> %d"%st)

print("== 5h. outgoing e-mail")
st,j,_=req("GET","mail")
check(st==200 and isinstance(j,dict), "mail settings readable when signed in -> %d"%st)
base=dict(j["settings"]) if st==200 else {}
base.update(enabled=False,host="",username="",password="",from_="")
base.pop("from_",None); base["from"]=""
for k,v in [("host","smtp.example.com\r\nRCPT TO:<x@y.co>"),("host","a b"),("from","pbx@example.com\r\nBcc: x@y.co"),("from","Name <pbx@example.com>"),
            ("username","u\r\nAUTH"),("password","p\r\nQUIT"),("security","ssl3"),("port",0),("port",70000),("max_attach_mb",500)]:
    st,_,_=req("PUT","mail",dict(base,username="u",**{k:v}) if k=="password" else dict(base,**{k:v}))
    check(st==422, "mail %s=%r refused -> %d"%(k,str(v)[:28],st))
st,_,_=req("PUT","mail",dict(base,enabled=True))
check(st==422, "e-mail can't be turned on without a server -> %d"%st)
st,_,_=req("PUT","mail",dict(base,host="127.0.0.1",port=9,security="starttls",**{"from":"pbx@example.com"},username="u",password="sekret-pw-123"))
check(st==200, "mail settings with a password saved -> %d"%st)
st,j,_=req("GET","mail")
check(st==200 and "sekret-pw-123" not in json.dumps(j), "mail password never returned")
st,_,_=req("PUT","mail",dict(base),csrf_on=False)
check(st==403, "changing mail settings needs the CSRF token -> %d"%st)
st,_,_=req("POST","mail/test",{"to":"a@example.com"},csrf_on=False)
check(st==403, "test e-mail needs the CSRF token -> %d"%st)
for to in ["a@example.com\r\nRCPT TO:<b@example.com>","a@example.com, b@example.com","<a@example.com>",""]:
    st,_,_=req("POST","mail/test",{"to":to})
    check(st in (422,429), "test e-mail to %r refused -> %d"%(to[:24],st))
st,_,_=req("POST","mail/test",{"to":"a@example.com","bcc":"b@example.com"})
check(st==400, "test e-mail rejects unknown fields -> %d"%st)
st,_,_=req("PUT","mail",dict(base))
check(st==200, "mail settings reset -> %d"%st)

print("== 5i. SIP blocking")
for bad in ["1.2.3.4\ndeny=0.0.0.0/0", "0.0.0.0/0", "10.0.0.0/8", "127.0.0.1", "::1", "1.2.3.4]", "1.2.3.4;x", "fe80::1%eth0", ""]:
    st,_,_=req("POST","security/sip/blocks",{"prefix":bad,"minutes":0,"note":""})
    check(st==422, "block %r refused -> %d"%(bad[:24],st))
st,_,_=req("POST","security/sip/blocks",{"prefix":"203.0.113.0/24","minutes":0,"note":"a\nb"})
check(st==422, "multi-line block note refused -> %d"%st)
st,_,_=req("POST","security/sip/blocks",{"prefix":"203.0.113.1","minutes":-5,"note":""})
check(st==422, "negative block time refused -> %d"%st)
st,_,_=req("POST","security/sip/blocks",{"prefix":"203.0.113.1","minutes":10,"note":""},csrf_on=False)
check(st==403, "blocking needs the CSRF token -> %d"%st)
st,_,_=req("DELETE","security/sip/blocks?prefix=203.0.113.1",csrf_on=False)
check(st==403, "unblocking needs the CSRF token -> %d"%st)
st,j,_=req("GET","security/sip")
g=j["settings"] if st==200 else {}
for k,v in [("max_failures",1),("max_failures",1000),("window_minutes",0),("block_minutes",999999),("trusted",["x; rm -rf /"]),("trusted",["1.2.3.4\nx"])]:
    st,_,_=req("PUT","security/sip/settings",dict(g,**{k:v}))
    check(st==422, "SIP blocking %s=%r refused -> %d"%(k,str(v)[:20],st))
st,_,_=req("PUT","security/sip/settings",dict(g,extra=1))
check(st==400, "SIP blocking settings reject unknown fields -> %d"%st)

print("== 5j. two-step sign-in and activity log")
for body in [{"ticket":"x"*40,"code":"123456"},{"ticket":"","code":""},{"ticket":"a","code":"1"*50}]:
    st,_,_=req("POST","login/totp",body,ck=False)
    check(st in (400,401), "made-up two-step ticket refused -> %d"%st)
st,_,_=req("POST","login/totp",{"ticket":"x"*40,"code":"123456"},origin=False,ck=False,headers={"Origin":"https://evil.example","Sec-Fetch-Site":"cross-site"})
check(st==403, "cross-site two-step code refused -> %d"%st)
for path,body in [("totp/start",{}),("totp/enable",{"code":"123456"}),("totp/disable",{"code":"123456"}),("totp/recovery",{"code":"123456"})]:
    st,_,_=req("POST",path,body,csrf_on=False)
    check(st==403, "%s needs the CSRF token -> %d"%(path,st))
st,_,_=req("POST","totp/enable",{"code":"123456"})
check(st in (403,422), "enabling without a scanned secret refused -> %d"%st)
st,_,_=req("POST","totp/disable",{"code":"123456"})
check(st in (403,422), "turning off with a wrong code refused -> %d"%st)
st,_,_=req("POST","users/notanid/totp/reset",{})
check(st in (403,404), "reset for an unknown account refused -> %d"%st)
st,j,_=req("GET","account")
check(st==200 and "totp_secret" not in json.dumps(j) and "recovery\"" not in json.dumps(j), "account endpoint never returns the secret or codes")
st,j,_=req("GET","audit?q=%3Cscript%3E&kind=bogus&offset=-5&limit=99999")
check(st==200 and isinstance(j.get("entries"),list), "activity log query with odd values handled -> %d"%st)
st,j,_=req("GET","audit")
check(st==200 and j["total"]>0, "activity log records this run")
txt=json.dumps(j)
check(PASS not in txt, "no passwords in the activity log")
st,_,body=req("GET","audit.csv")
check(st==200, "activity CSV -> %d"%st)


print("== 5k. health and alerts")
st,j,_=req("GET","health")
check(st==200 and isinstance(j.get("health",{}).get("checks"),list), "health snapshot -> %d"%st)
txt=json.dumps(j)
check("ha_token" not in txt and PASS not in txt, "health view has no tokens or passwords")
a=j["alerts"]
for k,v in [("notify","light.turn_on"),("notify","notify.x\nnotify.y"),("notify","notify.../x"),("notify","persistent_notification.dismiss"),
            ("email","a@b.co\r\nBcc: x@y.co"),("email","<script>@x.co")]:
    b=dict(a); b[k]=v
    st,_,_=req("PUT","health/alerts",b)
    check(st in (400,422), "alerts.%s=%r refused -> %d"%(k,v,st))
st,_,_=req("PUT","health/alerts",dict(a),csrf_on=False)
check(st==403, "alert settings need the CSRF token -> %d"%st)
st,_,_=req("POST","health/test",{},headers={"Origin":"https://evil.example"})
check(st==403, "test alert from a foreign origin refused -> %d"%st)
st,j2,_=req("POST","health/check",{})
check(st==200, "check now -> %d"%st)

print("== 5l. trusted HTTPS (local certificate authority)")
import subprocess, urllib.request
st,t,_=req("GET","tls")
check(st==200 and t.get("mode") in ("local","custom","proxy"), "tls status -> %d %s"%(st,t.get("mode") if isinstance(t,dict) else t))
check("PRIVATE KEY" not in json.dumps(t) and "BEGIN" not in json.dumps(t), "tls status has no keys or PEM")
if t.get("mode")=="local":
    strict=ssl.create_default_context(cafile=os.environ.get("SIPDECK_CA","/var/lib/sipdeck/tls/ca.pem"))
    try:
        c=http.client.HTTPSConnection(HOST,PORT,context=strict,timeout=10); c.request("GET","/api/session"); c.getresponse().read(); ok=True
    except Exception as e: ok=False; print("   ",e)
    check(ok, "browser-style check passes: certificate chains to the SipDeck CA and names %s"%HOST)
    def x509txt(der): return subprocess.run(["openssl","x509","-inform","DER","-noout","-text"],input=der,capture_output=True).stdout.decode()
    st,der,r=req("GET","tls/ca.crt")
    check(st==200 and r.getheader("Content-Type")=="application/x-x509-ca-cert", "CA download -> %d"%st)
    ca=x509txt(der)
    check("CA:TRUE" in ca and "pathlen:0" in ca, "CA can't sign other CAs (pathlen 0)")
    check("Name Constraints" in ca and "critical" in ca.split("Name Constraints")[1][:20] and "192.168.0.0" in ca, "CA is name-constrained to home-network addresses")
    leaf=ssl.get_server_certificate((HOST,PORT))
    lt=subprocess.run(["openssl","x509","-noout","-text"],input=leaf.encode(),capture_output=True).stdout.decode()
    check("CA:FALSE" in lt and "TLS Web Server Authentication" in lt, "served certificate is a leaf for servers only")
    m=re.search(r"Not Before: (.*)\n\s*Not After : (.*)",lt)
    if m:
        days=(time.mktime(time.strptime(m.group(2).strip(),"%b %d %H:%M:%S %Y %Z"))-time.mktime(time.strptime(m.group(1).strip(),"%b %d %H:%M:%S %Y %Z")))/86400
        check(days<=398, "leaf lasts %d days (browsers allow 398)"%days)
    st,p,r=req("GET","tls/ca.mobileconfig")
    check(st==200 and b"com.apple.security.root" in p and b"PRIVATE" not in p, "iPhone profile has only the public certificate")
    st,_,_=req("POST","tls/renew",{},csrf_on=False)
    check(st==403, "renew needs the CSRF token -> %d"%st)
    PROV=os.environ.get("SIPDECK_PROV")
    if PROV:
        try: pd=urllib.request.urlopen(PROV+"/sipdeck-ca.crt",timeout=5).read()
        except Exception as e: pd=b""
        check(pd==der, "provisioning server hands out the same CA certificate")
        for path in ["/ca-key.pem","/key.pem","/tls/ca-key.pem","/sipdeck-ca.crt/../ca-key.pem","/sipdeck-ca.key","/..%2fca-key.pem"]:
            try: code=urllib.request.urlopen(PROV+path,timeout=5).status; body=b""
            except urllib.error.HTTPError as e: code=e.code
            except Exception: code=0
            check(code in (400,403,404), "provisioning %s not served -> %d"%(path,code))

print("== 5m. guided setup")
for body in [{"pbx_host":"x\n[evil]"},{"pbx_host":"a b"}]:
    st,_,_=req("POST","wizard/address",body); check(st==422, "wizard address %r refused -> %d"%(body["pbx_host"],st))
for p_ in [{"name":"A\nsetvar=x","number":"777"},{"name":"A","number":"7;x"},{"name":"A","number":"778","email":"a@b.co\r\nBcc: x@y.co"}]:
    st,_,_=req("POST","wizard/people",{"people":[p_]}); check(st==422, "wizard person %r refused -> %d"%(p_,st))
st,_,_=req("POST","wizard/people",{"people":[{"name":"x"}]*51}); check(st==422, "more than 50 people refused -> %d"%st)
for k,v in [("username","u\nsecret=x"),("caller_id","1;Dial(x)")]:
    b={"username":"u","secret":"s","caller_id":"","ring":["0123456789abcdef"]}; b[k]=v
    st,_,_=req("POST","wizard/line",b); check(st==422, "wizard line %s=%r refused -> %d"%(k,v,st))
st,_,_=req("POST","wizard/people",{"people":[{"name":"x"}]},csrf_on=False); check(st==403, "wizard needs the CSRF token -> %d"%st)

print("== 5n. signed updates")
st,u,_=req("GET","update")
check(st==200 and "version" in u, "update status -> %d"%st)
check(not any(k in json.dumps(u) for k in ("PRIVATE","seed")), "update status has no key material")
st,_,_=req("POST","update/install",{},csrf_on=False); check(st==403, "install needs the CSRF token -> %d"%st)
st,_,_=req("POST","update/rollback",{},headers={"Origin":"https://evil.example"}); check(st==403, "rollback from a foreign origin refused -> %d"%st)
st,j,_=req("POST","update/install",{})
check(st in (403,409) , "install with nothing staged refused (or needs reauth) -> %d"%st)
st,j,_=req("POST","update/upload",b"\x1f\x8b junk",raw=True,ctype="application/gzip")
check(st in (403,409,422), "junk update upload refused -> %d"%st)
check(not os.path.exists("/etc/systemd/system/sipdeck-update.service") or "ExecStart=/usr/local/bin/sipdeck install-update" in open("/etc/systemd/system/sipdeck-update.service").read(), "update helper runs the installed program")
unit=open(os.path.join(REPO,"deploy/sipdeck.service")).read()
check("ProtectSystem=strict" in unit and "/usr/local/bin" not in unit.split("ReadWritePaths")[1], "the web service can't write its own program")

print("== 5o. Music Assistant")
st,mu,_=req("GET","music")
check(st==200 and "settings" in mu, "music settings -> %d"%st)
tok=mu["settings"].get("token","")
check(tok in ("","\u2022"*8), "the Music Assistant token is never sent back")
for k,v in [("url","http://ma.lan:8095\n[evil]"),("url","file:///etc/passwd"),("url","javascript:alert(1)"),("token","a b"),("server","ma.lan:3483\nx"),("server","ma.lan")]:
    b={"enabled":False,"url":"http://ma.lan:8095","token":"","server":"","speakers":[]}; b[k]=v
    st,_,_=req("PUT","music",b); check(st==422, "music %s=%r refused -> %d"%(k,v,st))
st,_,_=req("PUT","music",{"enabled":False,"url":"http://ma.lan:8095","speakers":[{"name":"x\nsetvar","page_group":"0123456789abcdef"}]})
check(st==422, "speaker with a bad name / no page group refused -> %d"%st)
for uri in ["javascript:alert(1)","library://x\n[evil]","","a"*600]:
    st,_,_=req("POST","music/speakers/0123456789abcdef/play",{"uri":uri}); check(st in (404,422,503), "play %r refused -> %d"%(uri[:30],st))
    st,_,_=req("POST","music/ringtone",{"uri":uri,"name":"x","start":0}); check(st in (422,503), "ringtone from %r refused -> %d"%(uri[:30],st))
st,_,_=req("POST","music/ringtone",{"uri":"library://track/1","name":"x","start":99999}); check(st in (422,503), "ringtone start past an hour refused -> %d"%st)
for body in [{"name":"m","shuffle":True,"media":[],"source":"ma","playlist":"library://x\n[evil]\nmode=custom"},
             {"name":"m","shuffle":True,"media":[],"source":"shell","playlist":"library://x"},
             {"name":"m","shuffle":True,"media":[],"source":"","playlist":"library://x"}]:
    st,_,_=req("POST","moh",body); check(st==422, "hold music %r refused -> %d"%(body["source"]+" "+body["playlist"][:20],st))
st,_,_=req("PUT","music",{"enabled":False,"url":"","speakers":[]},csrf_on=False); check(st==403, "music settings need the CSRF token -> %d"%st)
st,_,_=req("GET","music/tracks?q="+"x"*5000); check(st in (200,400,414,431,502,503), "very long search handled -> %d"%st)
lis=open("/proc/net/tcp").read()
for port in (4575,4576):
    hexp=":%04X"%port
    lines=[l.split() for l in lis.splitlines()[1:] if l.split()[1].endswith(hexp) and l.split()[3]=="0A"]
    check(all(l[1].startswith("0100007F") for l in lines), "music audio socket %d listens on loopback only (%d listeners)"%(port,len(lines)))
PROV=os.environ.get("SIPDECK_PROV")
if PROV:
    for path in ["/sipdeck-0123456789abcdef.wav","/sipdeck-../../etc/passwd.wav","/sipdeck-0123456789ABCDEF.wav"]:
        try: code=urllib.request.urlopen(PROV+path,timeout=5).status
        except urllib.error.HTTPError as e: code=e.code
        except Exception: code=0
        check(code in (401,403,404), "ringtone %s needs the provisioning password -> %d"%(path,code))

print("== 6. request limits")
st,_,_=req("POST","extensions",b'{"number":"1","name":"'+b"A"*(3<<20)+b'"}',raw=True)
check(st in (400,413), "3 MB JSON body refused -> %d"%st)
st,_,_=req("POST","extensions",b'{"number":"151","name":"x","isAdmin":true}',raw=True)
check(st==400, "unknown JSON fields refused -> %d"%st)
st,_,_=req("POST","tts/preview",{"text":"a"*5000,"voice":"piper:en_US-lessac-high"})
check(st==422, "TTS text over 1500 chars refused -> %d"%st)

print("== 7. stored XSS cannot execute (UI never uses innerHTML)")
js="\n".join(l for f in ("app.js","ui.js","voice.js","flow.js","accounts.js","phonesettings.js","intercom.js","people.js","doors.js","calls.js","backups.js","mail.js","security.js","activity.js","health.js","wizard.js","updates.js","music.js") for l in open(os.path.join(REPO,"web/static",f)).read().split("\n") if not l.strip().startswith("//"))
check(not re.search(r"innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(|new Function", js), "no HTML-string sinks in the front-end")

print("== 8. login brute force")
cookie_saved=cookie; cookie=None
codes=[]
for i in range(12):
    st,j,_=req("POST","login",{"username":USER,"password":"wrong-%d"%i}); codes.append(st)
check(429 in codes, "lockout kicks in after repeated failures: %s"%codes)
st,j,_=req("POST","login",{"username":USER,"password":PASS})
check(st==429, "even the right password is refused while locked out -> %d"%st)
cookie=cookie_saved
st,_,_=req("GET","extensions"); check(st==200, "existing session unaffected")

print("== 8b. provisioning password stays hidden")
st,pi,_=req("GET","provisioning")
check(st==200 and "password" not in pi and "••••" in pi.get("url",""), "provisioning info hides the password -> %d"%st)
st,_,_=req("POST","provisioning/reveal",{},csrf_on=False)
check(st==403, "revealing it needs the CSRF token -> %d"%st)
st,pr,_=req("POST","provisioning/reveal",{})
check((st==200 and pr.get("password") and pr["password"] in pr.get("url","")) or (st==403 and pr.get("reauth")), "revealing it works for a recent sign-in, else asks to confirm -> %d"%st)

print("== 9. provisioning brute force (runs last: blocks this address for 15 min)")
if PROV:
    import base64, concurrent.futures
    def prov_get(path, auth=None):
        r=urllib.request.Request(PROV+path)
        if auth: r.add_header("Authorization","Basic "+base64.b64encode(auth.encode()).decode())
        try: return urllib.request.urlopen(r,timeout=10).status
        except urllib.error.HTTPError as e: return e.code
        except Exception: return 0
    pre=[prov_get("/y000000000000.cfg") for _ in range(25)]
    check(all(c==401 for c in pre), "asking without a password (the phone's first request) never blocks: %s"%sorted(set(pre)))
    with concurrent.futures.ThreadPoolExecutor(8) as ex:
        codes=list(ex.map(lambda i: prov_get("/y000000000000.cfg","prov%d:wrong-password"%i), range(24)))
    check(429 in codes, "wrong provisioning passwords get the address blocked: %s"%sorted(set(codes)))
    check(prov_get("/pb/000000000000000000000000/yealink.xml")==429, "a blocked address gets nothing, phone book included")
print("FAILS:",fails); sys.exit(1 if fails else 0)
