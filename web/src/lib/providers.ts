export type ProviderType = "openai" | "anthropic";
export type ProviderPreset = {
  id: string;
  label: string;
  note?: string;
  group: "Hosted" | "Local / self-hosted" | "Custom";
  name: string;
  type: ProviderType;
  base_url: string;
};
// Base URLs are the providers' public OpenAI-compatible (or native Anthropic) endpoints.
// Check each provider's docs if a call fails; paths occasionally change.
const hosted = (
  id: string,
  label: string,
  type: ProviderType,
  base_url: string,
  note?: string,
): ProviderPreset => ({ id, label, note, group: "Hosted", name: id, type, base_url });
const local = (id: string, label: string, port: number): ProviderPreset => ({
  id,
  label,
  note: "on the Docker host",
  group: "Local / self-hosted",
  name: id,
  type: "openai",
  base_url: `http://host.docker.internal:${port}/v1`,
});
export const providerPresets: ProviderPreset[] = [
  hosted("openai", "OpenAI", "openai", "https://api.openai.com/v1", "GPT-class models"),
  hosted("anthropic", "Anthropic", "anthropic", "https://api.anthropic.com/v1", "Claude models"),
  hosted(
    "gemini",
    "Google Gemini",
    "openai",
    "https://generativelanguage.googleapis.com/v1beta/openai",
    "OpenAI-compatible API",
  ),
  hosted("xai", "xAI Grok", "openai", "https://api.x.ai/v1"),
  hosted(
    "openrouter",
    "OpenRouter",
    "openai",
    "https://openrouter.ai/api/v1",
    "one key, many models",
  ),
  hosted("fireworks", "Fireworks AI", "openai", "https://api.fireworks.ai/inference/v1"),
  hosted("groq", "Groq", "openai", "https://api.groq.com/openai/v1"),
  hosted("together", "Together AI", "openai", "https://api.together.xyz/v1"),
  hosted("deepinfra", "DeepInfra", "openai", "https://api.deepinfra.com/v1/openai"),
  hosted("mistral", "Mistral AI", "openai", "https://api.mistral.ai/v1"),
  hosted("deepseek", "DeepSeek", "openai", "https://api.deepseek.com/v1"),
  hosted("cerebras", "Cerebras", "openai", "https://api.cerebras.ai/v1"),
  hosted("perplexity", "Perplexity", "openai", "https://api.perplexity.ai"),
  hosted(
    "huggingface",
    "Hugging Face",
    "openai",
    "https://router.huggingface.co/v1",
    "Inference router",
  ),
  hosted(
    "alibaba",
    "Alibaba Cloud (Qwen, international)",
    "openai",
    "https://dashscope-intl.aliyuncs.com/compatible-mode/v1",
  ),
  hosted(
    "alibaba-cn",
    "Alibaba Cloud (Qwen, China)",
    "openai",
    "https://dashscope.aliyuncs.com/compatible-mode/v1",
  ),
  local("ollama", "Ollama", 11434),
  local("vllm", "vLLM", 8000),
  local("lmstudio", "LM Studio", 1234),
  local("llamacpp", "llama.cpp server", 8080),
  {
    id: "custom-openai",
    label: "Custom OpenAI-compatible",
    note: "any /v1 endpoint",
    group: "Custom",
    name: "",
    type: "openai",
    base_url: "",
  },
  {
    id: "custom-anthropic",
    label: "Custom Anthropic-compatible",
    group: "Custom",
    name: "",
    type: "anthropic",
    base_url: "",
  },
];
