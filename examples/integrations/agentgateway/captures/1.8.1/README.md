# Native Agentgateway 1.8.1 Profile Fixtures

These synthetic captures came from the released native agentgateway v1.8.1
binary, not from fabricated OTLP model attributes. Each contains six successful
requests: Chat Completions, Responses and Messages, each nonstreaming and
streaming. There are six server spans and six outbound client spans. No paid
provider was called. Identity values and provider responses are synthetic.

The source protobufs were decoded with the OTLP Go protobuf library. These JSON
projections preserve the decoded fields, changing only the protobuf JSON
base64 trace/span IDs into the OTLP JSON hexadecimal representation. No stream
marker, response model, usage field or zero-valued cache field was added.

| Fixture | Original protobuf SHA-256 |
| --- | --- |
| `native-profiles-r2.json` | `050f74ea7cc5161118721776fe4d3c7238717f6560de216e91ea77dcc79ae69e` |
| `native-profiles-cache.json` | `04db0306c70effc18c8eeb5e6c6438b0f4d5de69da7731296a81761cc0b63d6b` |

Both modes emit span-local `gen_ai.operation.name=chat`, the protocol's exact
`url.path`, and `gen_ai.response.model=served`. Neither mode emits a native
stream flag. The request models differ from the response model. Span names,
session values, timing fields and request/dispatch names are not confirmation
of served identity and do not select these profiles.

The r2 fixture reports 11 input and 3 output tokens for every server span, with
no cache split. The cache fixture reports 11 input, 5 cache-read and 3 output
tokens on OpenAI paths. Messages reports inclusive input 18 (11 uncached + 5
read + 2 created), and output 3. Its `gen_ai.usage.cache_creation.input_tokens`
uses an existing default Collector alias; cache tokens must not be added again.
OpenAI emits `gen_ai.usage.reasoning_tokens=1`; that name is not the default
Collector reasoning-output alias. It remains uncounted by default; the 1.8.1
recipe and native integration test explicitly configure
`weights.reasoning_output_tokens_from` as `[gen_ai.usage.reasoning_tokens,
gen_ai.usage.reasoning.output_tokens]`. This records four reasoning tokens from
the four OpenAI server spans without increasing the 18 output-token total.
The two Messages spans do not report reasoning and remain unreported. Missing
OpenAI cache-write usage remains missing, not an inferred zero.

The profile unit tests consume these captures unchanged. Synthetic mutation
tests are separate and explicitly supply complete cache splits when testing
complete pricing cohorts. Native Collector replay over real OTLP gRPC is a
separate integration gate; capture inspection and unit tests do not qualify
container runtime.
