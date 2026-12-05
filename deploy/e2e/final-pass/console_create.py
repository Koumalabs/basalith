# console_create.py <password file> <name>...: creates projects through the
# console API (127.0.0.1:7400), like the browser. Only writes the name, the
# HTTP code and the time; never the password or the URLs.
import http.cookiejar, json, sys, time, urllib.request, urllib.error
B = "http://127.0.0.1:7400"
pw = open(sys.argv[1]).read().strip()
cj = http.cookiejar.CookieJar()
op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))
def req(method, path, body, csrf=None):
    h = {"Content-Type": "application/json", "Origin": B}
    if csrf: h["X-CSRF-Token"] = csrf
    r = urllib.request.Request(B + path, data=json.dumps(body).encode(), headers=h, method=method)
    try:
        with op.open(r, timeout=60) as resp: return resp.status, json.loads(resp.read() or b"{}")
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read() or b"{}")
st, s = req("POST", "/api/v1/session", {"email": "toi@exemple.com", "password": pw})
print("session", st, flush=True)
csrf = s.get("csrfToken")
for name in sys.argv[2:]:
    t = time.time()
    st, body = req("POST", "/api/v1/projects", {"name": name}, csrf)
    print("%s console %s %s %.2fs %s" % (time.strftime("%T"), name, st, time.time() - t, body.get("message", body.get("error", "")) if st >= 300 else ""), flush=True)
