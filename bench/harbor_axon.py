"""Harbor BaseAgent adapter for Axon (static linux/amd64 binary).

Usage:
    harbor run -d terminal-bench@2.0 --agent-import-path scripts.eval.harbor_axon:AxonHarborAgent ...
"""

from __future__ import annotations

import glob
import json
import os
import tempfile
from pathlib import Path

import certifi
from harbor.agents.base import BaseAgent
from harbor.environments.base import BaseEnvironment
from harbor.models.agent.context import AgentContext


def _load_openrouter_key() -> str:
    env_file = Path.home() / ".config" / "axon" / ".env"
    if env_file.is_file():
        for line in env_file.read_text(encoding="utf-8", errors="ignore").splitlines():
            line = line.strip()
            if line.startswith("OPENROUTER_API_KEY="):
                val = line.split("=", 1)[1].strip().strip('"').strip("'")
                if val:
                    return val
    key = os.environ.get("OPENROUTER_API_KEY", "").strip()
    if key:
        return key
    raise RuntimeError("OPENROUTER_API_KEY not found in ~/.config/axon/.env or environment")


class AxonHarborAgent(BaseAgent):
    """Runs Axon inside any Harbor task container via its static Linux binary."""

    @staticmethod
    def name() -> str:
        return "axon"

    def version(self) -> str | None:
        return os.environ.get("AXON_HARBOR_VERSION", "v2.17.185")

    async def setup(self, environment: BaseEnvironment) -> None:
        bin_path = Path(os.environ.get("AXON_LINUX_BIN", r"C:\tmp\harbor-axon\axon_linux_amd64"))
        if not bin_path.is_file():
            raise FileNotFoundError(f"Axon Linux binary not found at {bin_path}")

        # The launcher, and beside it the programs it opens for one prompt.
        await environment.upload_file(bin_path, "/usr/local/bin/axon")
        for name in ("axon-coder", "axon-terminal", "axon-daemon"):
            await environment.upload_file(bin_path.with_name(f"{name}_linux_amd64"), f"/usr/local/bin/{name}")
        res = await environment.exec("chmod +x /usr/local/bin/axon* && mkdir -p /tmp/axon-xdg/axon /logs/agent/axon-data")
        if res.return_code != 0:
            raise RuntimeError(f"axon setup failed ({res.return_code}): {res.stderr or res.stdout}")

        model = self._target_model()
        route = os.environ.get("AXON_ROUTE", "cloudflare")
        effort = os.environ.get("AXON_REASONING_EFFORT", "low")
        ctx_limit = int(os.environ.get("AXON_CONTEXT_LIMIT", "100000"))

        cfg_yaml = f"""provider: openrouter
model: {model}
providers:
  openrouter:
    base_url: https://openrouter.ai/api
    api_key: ${{OPENROUTER_API_KEY}}
    models:
      {model}: {{route: {route}, only: true}}
pruner:
  mode: extreme
  growth_tokens: 8000
  max_tokens: 16000
  timeout: 5m
context_limit: {ctx_limit}
"""
        models_json = json.dumps({
            "provider": "openrouter",
            "model": model,
            "route": route,
            "browser": False,
            "mentor": False,
            "reasoning_effort": effort,
        })

        api_key = _load_openrouter_key()

        with tempfile.TemporaryDirectory() as td:
            p_cfg = Path(td) / "axon.yaml"
            p_mod = Path(td) / "models.json"
            p_env = Path(td) / ".env"
            p_cfg.write_text(cfg_yaml, encoding="utf-8", newline="\n")
            p_mod.write_text(models_json + "\n", encoding="utf-8", newline="\n")
            p_env.write_text(f"OPENROUTER_API_KEY={api_key}\n", encoding="utf-8", newline="\n")
            await environment.upload_file(p_cfg, "/tmp/axon-config.yaml")
            await environment.upload_file(p_cfg, "/tmp/axon-xdg/axon/axon.yaml")
            await environment.upload_file(p_mod, "/tmp/axon-xdg/axon/models.json")
            await environment.upload_file(p_env, "/tmp/axon-xdg/axon/.env")
        await environment.upload_file(Path(certifi.where()), "/tmp/axon-cacert.pem")
        for cat in (Path.home() / ".config" / "axon").glob("catalog*.json"):
            await environment.upload_file(cat, f"/tmp/axon-xdg/axon/{cat.name}")
        await environment.exec("chmod 600 /tmp/axon-xdg/axon/.env")

    def _target_model(self) -> str:
        if os.environ.get("AXON_MODEL"):
            return os.environ["AXON_MODEL"]
        if self.model_name:
            m = self.model_name
            if m.startswith("openrouter/"):
                m = m[len("openrouter/"):]
            return m
        return "deepseek/deepseek-v4.1-flash-1214"

    async def run(
        self,
        instruction: str,
        environment: BaseEnvironment,
        context: AgentContext,
    ) -> None:
        api_key = _load_openrouter_key()

        with tempfile.TemporaryDirectory() as td:
            p_prompt = Path(td) / "prompt.txt"
            p_prompt.write_text(instruction, encoding="utf-8", newline="\n")
            await environment.upload_file(p_prompt, "/tmp/axon-prompt.txt")

        cmd = (
            "AXON_DATA_DIR=/logs/agent/axon-data "
            "XDG_CONFIG_HOME=/tmp/axon-xdg "
            "AXON_MEMORY=/tmp/axon-empty-memory.jsonl "
            "SSL_CERT_FILE=/tmp/axon-cacert.pem "
            '/usr/local/bin/axon -config /tmp/axon-config.yaml -prompt "$(cat /tmp/axon-prompt.txt)" '
            "> /logs/agent/axon.log 2>&1"
        )
        res = await environment.exec(
            cmd,
            env={"OPENROUTER_API_KEY": api_key},
        )
        context.metadata = context.metadata or {}
        context.metadata["axon_exit_code"] = res.return_code
        await self._populate_session_metrics(environment, context)

    async def _populate_session_metrics(
        self, environment: BaseEnvironment, context: AgentContext
    ) -> None:
        raw: str | None = None
        sess_glob = str(self.logs_dir / "axon-data" / "sessions" / "*.json")
        files = glob.glob(sess_glob)
        if files:
            newest = max(files, key=os.path.getsize)
            try:
                raw = Path(newest).read_text(encoding="utf-8")
            except Exception:
                raw = None
        if not raw:
            res = await environment.exec(
                'f=$(ls -S /logs/agent/axon-data/sessions/*.json 2>/dev/null | head -n 1); [ -n "$f" ] && cat "$f"'
            )
            if res.return_code == 0 and res.stdout and res.stdout.strip():
                raw = res.stdout
        if not raw:
            return
        try:
            s = json.loads(raw)
        except Exception:
            return
        asst = [m for m in s.get("messages", []) if m.get("role") == "assistant"]
        calls = [c["function"]["name"] for m in asst for c in (m.get("tool_calls") or [])]
        context.n_input_tokens = s.get("prompt_tokens", 0)
        context.n_cache_tokens = s.get("cached_tokens", 0)
        context.n_output_tokens = s.get("completion_tokens", 0)
        context.cost_usd = round(float(s.get("cost", 0.0)), 6)
        context.metadata = context.metadata or {}
        context.metadata.update({
            "requests": s.get("requests", len(asst)),
            "tool_calls": len(calls),
            "calls_per_reply": round(len(calls) / max(1, len(asst)), 2),
        })
