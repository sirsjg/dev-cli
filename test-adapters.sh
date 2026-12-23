#!/bin/sh
# Exercise real broker, CLI and worker binaries with offline provider stand-ins.
set -eu
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cat > "$dir/stub" <<'STUB'
#!/bin/sh
set -eu
case "$1" in
 app-server)
 read -r init
 echo '{"id":1,"result":{}}'
 read -r initialized
 read -r query
 echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":17,"windowDurationMins":300,"resetsAt":4102444800}}}}'
 exit ;;
 --version) echo "1.2.3"; exit ;;
 login) echo "Logged in using ChatGPT"; exit ;;
 auth) echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","subscriptionType":"max"}'; exit ;;
esac
test -z "${OPENAI_API_KEY:-}${ANTHROPIC_API_KEY:-}${POOL_HOME:-}${DEV_USER:-}"
test ! -e internal/orders/fixture.txt
grep -q 'TODO handle empty orders'
case "$1" in
 exec)
 cat <<'JSON'
{"type":"item.completed","item":{"type":"agent_message","text":"{\"summary\":\"Completed fixture.\",\"path\":\"internal/orders/fixture.txt\",\"old\":\"TODO handle empty orders\\n\",\"new\":\"DONE handle empty orders\\n\"}"}}
{"type":"turn.completed","usage":{"input_tokens":12,"output_tokens":5}}
JSON
 ;;
 --safe-mode)
 cat <<'JSON'
{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"StructuredOutput"}}}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"summary\":\"Completed fix"}}}
{"type":"result","subtype":"success","is_error":false,"structured_output":{"summary":"Completed fixture.","path":"internal/orders/fixture.txt","old":"TODO handle empty orders\n","new":"DONE handle empty orders\n"},"usage":{"input_tokens":12,"output_tokens":5}}
JSON
 ;;
 *) exit 1 ;;
esac
STUB
chmod +x "$dir/stub"
for name in codex claude; do
 ln -s "$dir/stub" "$dir/$name"
 echo "Testing $name with simulated provider output"
 PATH="$dir:$PATH" OPENAI_API_KEY=sentinel ANTHROPIC_API_KEY=sentinel ./demo.sh --live "$name" > "$dir/log" || { cat "$dir/log"; exit 1; }
 if [ "$name" = codex ]; then grep 'Sharing .*5h 83%' "$dir/log"; fi
 grep '12 input · 5 output' "$dir/log"
 grep 'One job complete' "$dir/log"
done
