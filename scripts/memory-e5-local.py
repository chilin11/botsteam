#!/usr/bin/env python3
"""Optional offline acceptance encoder; not started or shipped by BotsTeam."""

import argparse
import json
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import numpy as np
import onnxruntime as ort
from tokenizers import Tokenizer


def make_encoder(directory):
    options = ort.SessionOptions()
    options.intra_op_num_threads = 4
    options.inter_op_num_threads = 1
    session = ort.InferenceSession(str(directory / "model.onnx"), options, providers=["CPUExecutionProvider"])
    tokenizer = Tokenizer.from_file(str(directory / "tokenizer.json"))
    tokenizer.enable_padding(pad_id=tokenizer.token_to_id("<pad>") or 0)
    input_names = [item.name for item in session.get_inputs()]

    def encode(texts):
        items = tokenizer.encode_batch(texts)
        if max(len(item.ids) for item in items) > 512:
            raise ValueError("embedding input exceeds model context")
        values = {"input_ids": [x.ids for x in items], "attention_mask": [x.attention_mask for x in items],
                  "token_type_ids": [x.type_ids for x in items]}
        hidden = session.run(None, {name: np.asarray(values[name], dtype=np.int64) for name in input_names})[0]
        mask = np.asarray(values["attention_mask"], dtype=np.float32)[..., None]
        pooled = (hidden * mask).sum(axis=1) / mask.sum(axis=1)
        return (pooled / np.maximum(np.linalg.norm(pooled, axis=1, keepdims=True), 1e-12)).tolist()

    return encode


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", required=True, type=Path, help="Verified local model.onnx and tokenizer.json")
    parser.add_argument("--port", type=int, default=18085)
    parser.add_argument("--alias", default="bots-memory-e5-onnx-ca456c06")
    args = parser.parse_args()
    if not 1 <= args.port <= 65535:
        parser.error("invalid port")
    encode = make_encoder(args.directory)
    encode(["query: warmup"])

    class Handler(BaseHTTPRequestHandler):
        def setup(self):
            super().setup()
            self.connection.settimeout(3)

        def log_message(self, *_args):
            pass  # Never log query, contents or upstream exceptions.

        def reply(self, code, payload):
            raw = json.dumps(payload, separators=(",", ":"), allow_nan=False).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def do_GET(self):
            self.reply(200 if self.path == "/health" else 404, {})

        def do_POST(self):
            if self.path != "/v1/embeddings":
                self.reply(404, {})
                return
            try:
                length = int(self.headers.get("Content-Length", "0"))
                if not 0 < length <= 32768:
                    raise ValueError("invalid request length")
                body = json.loads(self.rfile.read(length))
                items = body["input"]
                if body["model"] != args.alias or not isinstance(items, list) or not 1 <= len(items) <= 16:
                    raise ValueError("invalid model or batch")
                if any(not isinstance(item, str) or not 0 < len(item.encode()) <= 2048 for item in items):
                    raise ValueError("invalid embedding text")
                result = encode(items)
            except (KeyError, TypeError, ValueError, OSError):
                self.reply(400, {"error": "invalid embedding request"})
                return
            except Exception:
                self.reply(500, {"error": "local encoder failed"})
                return
            self.reply(200, {"model": args.alias, "data": [{"index": i, "embedding": x} for i, x in enumerate(result)]})

    with HTTPServer(("127.0.0.1", args.port), Handler) as server:
        print(f"Offline E5 fixture: 127.0.0.1:{args.port}", flush=True)
        server.serve_forever()


if __name__ == "__main__":
    main()
