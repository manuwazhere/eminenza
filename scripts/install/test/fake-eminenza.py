#!/usr/bin/python3 -I
# A program that the scripts take for Eminenza. NAME and MODE are written by
# run.sh: ok, crash (ends at once), mute (never answers), late (answers, then
# ends). It "migrates" the data: a line with its name in the database.
import http.server, os, sys, threading, time

NAME, MODE = "@NAME@", "@MODE@"
if sys.argv[1:] == ["version"]:
    print("eminenza", NAME, "· prova")
    print("compilato con python")
    sys.exit()
data = os.environ["DATA_DIR"]
with open(data + "/eminenza.db", "a") as f:
    f.write("schema di " + NAME + "\n")
os.makedirs(data + "/torrent", exist_ok=True)
print("starting", NAME, flush=True)
if MODE == "crash":
    sys.exit("fatal: database più nuovo di questo binario" if "nuovo" in NAME else "fatal: rotto")
if MODE == "mute":
    time.sleep(1000)


class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"ok\n")

    def log_message(self, *a):
        pass


http.server.HTTPServer.allow_reuse_address = True
s = http.server.HTTPServer(("127.0.0.1", int(os.environ.get("LISTEN_ADDR", ":8787").split(":")[-1])), H)
if MODE == "late":
    threading.Timer(1.5, lambda: os._exit(1)).start()
s.serve_forever()
