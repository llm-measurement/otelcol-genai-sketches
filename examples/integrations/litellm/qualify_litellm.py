# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Check the installed LiteLLM callback with a local mock, without provider keys."""
import argparse
import json
import os
from pathlib import Path
from http.client import HTTPConnection
import socket
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

SOURCE = Path(__file__).resolve().parent
PROMPT = 'PRIVATE_LITELLM_CURRENT_PROMPT'
REPLY = 'PRIVATE_LITELLM_CURRENT_REPLY'
USER = 'PRIVATE_LITELLM_CURRENT_USER@example.invalid'


class MockProvider(BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers['Content-Length']))
        case = self.server.case
        body = {'id': 'chatcmpl-synthetic', 'object': 'chat.completion',
                'created': 1, 'model': 'gpt-4o-mini',
                'choices': [{'index': 0, 'message': {'role': 'assistant', 'content': REPLY},
                             'finish_reason': 'stop'}]}
        if case['raw_usage'] is not None:
            body['usage'] = case['raw_usage']
        self.send_response(200)
        self.send_header('Content-Type', 'text/event-stream' if case['stream'] else 'application/json')
        self.end_headers()
        if case['stream']:
            chunk = {'id': body['id'], 'object': 'chat.completion.chunk', 'created': 1,
                     'model': body['model'], 'choices': [{'index': 0, 'delta': {'content': REPLY},
                                                        'finish_reason': None}]}
            self.wfile.write(('data: ' + json.dumps(chunk) + '\n\n').encode())
            chunk['choices'] = [{'index': 0, 'delta': {}, 'finish_reason': 'stop'}]
            self.wfile.write(('data: ' + json.dumps(chunk) + '\n\n').encode())
            if 'usage' in body:
                chunk.update(choices=[], usage=body['usage'])
                self.wfile.write(('data: ' + json.dumps(chunk) + '\n\n').encode())
            self.wfile.write(b'data: [DONE]\n\n')
        else:
            self.wfile.write(json.dumps(body).encode())

    def log_message(self, *_args):
        pass


def export_fixture(endpoint, encoded):
    parsed = urlparse(endpoint)
    connection = HTTPConnection(parsed.hostname, parsed.port, timeout=10)
    try:
        connection.request('POST', parsed.path or '/v1/traces', encoded,
                           {'Content-Type': 'application/json'})
        response = connection.getresponse()
        assert response.status == 200, ('OTLP status', response.status)
        response.read()
    finally:
        connection.close()


def main():
    if not __debug__:
        raise SystemExit('Run without Python optimization; qualification uses assertions')
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--otlp-endpoint', help='optional loopback OTLP/HTTP endpoint')
    args = parser.parse_args()
    output = args.output.resolve()
    repo = SOURCE.parents[2]
    if output == repo or repo in output.parents:
        parser.error('keep qualification output outside the checkout')
    if args.otlp_endpoint:
        endpoint = urlparse(args.otlp_endpoint)
        if (endpoint.scheme != 'http' or endpoint.hostname not in ('127.0.0.1', 'localhost', '::1')
                or endpoint.username or endpoint.password or endpoint.query or endpoint.fragment):
            parser.error('OTLP endpoint must be a credential-free loopback HTTP URL')
    os.umask(0o077)
    output.mkdir(parents=True, exist_ok=False)
    for key in list(os.environ):
        if key.startswith('OTEL_EXPORTER_OTLP'):
            os.environ.pop(key)
    os.environ.update(LITELLM_LOCAL_MODEL_COST_MAP='True', LITELLM_TELEMETRY='False',
                      OTEL_EXPORTER='in_memory',
                      OTEL_SEMCONV_STABILITY_OPT_IN='gen_ai_latest_experimental',
                      OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT='NO_CONTENT')

    # Imports cannot open remote connections; only this process's loopback mock is reachable.
    connect = socket.socket.connect

    def local_connect(sock, address):
        if not isinstance(address, tuple) or address[0] not in ('127.0.0.1', '::1'):
            raise RuntimeError('qualification refused a non-loopback connection')
        return connect(sock, address)

    socket.socket.connect = local_connect
    import litellm
    from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter
    from provenance_callback import callback

    litellm.turn_off_message_logging = True
    litellm.callbacks = [callback]
    exporter = callback.config.exporter
    assert isinstance(exporter, InMemorySpanExporter), 'qualification requires in-memory capture'
    cases = json.loads((SOURCE / 'usage-cases.json').read_text())['cases']
    cases += [
        {'name': 'genuine_zero', 'raw_usage': {'prompt_tokens': 0, 'completion_tokens': 0},
         'expected': ['provider_reported', 'provider_reported']},
        {'name': 'subsets', 'raw_usage': {'prompt_tokens': 80, 'completion_tokens': 20,
                                        'prompt_tokens_details': {'cached_tokens': 60},
                                        'completion_tokens_details': {'reasoning_tokens': 8}},
         'expected': ['provider_reported', 'provider_reported']},
    ]
    server = ThreadingHTTPServer(('127.0.0.1', 0), MockProvider)
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    rows, captured = [], []
    try:
        for index, case in enumerate(cases):
            case['stream'] = case['name'].startswith('stream_')
            server.case = case
            exporter.clear()
            response = litellm.completion(
                model='openai/gpt-4o-mini', api_base=f'http://127.0.0.1:{server.server_port}/v1',
                api_key='synthetic-only', messages=[{'role': 'user', 'content': PROMPT}],
                user=USER, stream=case['stream'], num_retries=0,
                **({'stream_options': {'include_usage': True}} if case['stream'] else {}))
            if case['stream']:
                list(response)
            deadline = time.monotonic() + 10
            while True:
                callback._tracer_provider.force_flush(timeout_millis=1000)
                spans = [s for s in exporter.get_finished_spans()
                         if s.attributes.get('gen_ai.request.model')]
                if spans or time.monotonic() >= deadline:
                    break
                time.sleep(0.02)
            assert len(spans) == 1, (case['name'], 'model span count', len(spans))
            span = spans[0]
            attrs = dict(span.attributes)
            assert PROMPT not in span.to_json() and REPLY not in span.to_json(), case['name']
            observed = [attrs.get(f'gen_ai_sketch.usage.{field}.provenance')
                        for field in ('input', 'output')]
            expected = ['unknown', 'unknown'] if case['stream'] else case['expected']
            assert observed == expected, (case['name'], observed, expected)
            assert attrs.get('llm.user') == USER, (case['name'], 'missing llm.user')
            if case['name'] == 'subsets':
                assert attrs.get('gen_ai.usage.cache_read.input_tokens') == 60
                assert attrs.get('gen_ai.usage.reasoning.output_tokens') == 8
            allowed = {key: value for key, value in attrs.items()
                       if key.startswith(('gen_ai.', 'gen_ai_sketch.usage.')) or key == 'llm.user'}
            allowed = {key: value for key, value in allowed.items()
                       if isinstance(value, (str, int, bool)) and not key.endswith('.id')}
            rows.append({'case': case['name'], 'attributes': allowed})
            captured.append({'traceId': f'{index + 1:032x}', 'spanId': f'{index + 1:016x}',
                             'name': 'chat gpt-4o-mini', 'kind': 3,
                             'attributes': [{'key': key, 'value':
                                             {'boolValue': value} if type(value) is bool else
                                             {'intValue': str(value)} if type(value) is int else
                                             {'stringValue': value}}
                                            for key, value in allowed.items()]})
    finally:
        server.shutdown()
        server.server_close()
        worker.join(timeout=5)
        callback._tracer_provider.shutdown()
        socket.socket.connect = connect
    fixture = {'resourceSpans': [{'scopeSpans': [{'spans': captured}]}]}
    encoded = json.dumps(fixture, indent=2).encode()
    (output / 'otlp.json').write_bytes(encoded)
    (output / 'results.json').write_text(json.dumps(rows, indent=2) + '\n')
    if args.otlp_endpoint:
        export_fixture(args.otlp_endpoint, encoded)
    print(json.dumps({'litellm': '1.114.2', 'passed': len(rows), 'real_provider_calls': 0}))


if __name__ == '__main__':
    main()
