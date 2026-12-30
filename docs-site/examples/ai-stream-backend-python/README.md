# `wukongim-ai-backend`

Zero-dependency Python 3.10+ **trusted-backend** helper for WuKongIM v3 (`wukongim_ai_backend/client.py`). Copy `client.py` directly into a FastAPI / Django / LangGraph service or install with `pip install -e .` to bridge any sync `Iterable[str]` or `AsyncIterable[str]` (OpenAI Async SDK, Anthropic, Google GenAI, LangChain) into durable WuKongIM v3 channels in one call.

## Quick Usage

```python
import os
from wukongim_ai_backend import WuKongBackendClient

wk = WuKongBackendClient(api_url=os.environ.get("WK_API_URL", "http://127.0.0.1:5001"))

# 1. Provision browser/mobile credentials in your authenticated FastAPI endpoint
wk.provision_device_token(uid="alice", token="alice-session-token", device_flag=1)
route = wk.resolve_route("alice")  # {"ws_url": "ws://127.0.0.1:5200", "tcp_addr": "127.0.0.1:5100"}

# 2. Pipe any async LLM token stream into a person (1), group (2), support (10), or AgentGroup (12) channel
result = await wk.pipe_text_stream_async(
    from_uid="ai-assistant",
    channel_id="alice",
    channel_type=1,
    stream=async_llm_chunks(),
)

# 3. Recover committed messages + full AI stream snapshots on reconnect
history = wk.sync_channel_messages(login_uid="alice", channel_id="ai-assistant", channel_type=1)
```

## Verify Locally

```bash
python3 -m unittest discover -s tests -p 'test_*.py'
```
