---
title: Model notices
permalink: /llama-notice/
---

# Model notices

## Llama 3.2 (Scene hooks)

Curator's optional **Scene hooks** feature is **Built with Llama**. When you turn it
on, Curator downloads Meta's Llama 3.2 3B Instruct model (quantised to GGUF Q4_K_M)
and runs it locally. Curator does not include or redistribute the model files.

Llama 3.2 is licensed under the Llama 3.2 Community License, Copyright © Meta
Platforms, Inc. All Rights Reserved. Use of the model is subject to the
[Llama 3.2 Community License](https://www.llama.com/llama3_2/license/) and the
[Llama 3.2 Acceptable Use Policy](https://www.llama.com/llama3_2/use-policy/).

The model is run by [llama.cpp](https://github.com/ggml-org/llama.cpp) (MIT
License, Copyright © 2023–2026 The ggml authors). Curator's build of its server, for Linux
x64 and arm64, is attached to the
[llama-server-b13132 release](https://github.com/mrx-31415/stash-curator/releases/tag/llama-server-b13132)
with llama.cpp's licence; `scripts/build_llama_server.sh` rebuilds it. On Windows
and macOS, Curator uses llama.cpp's own
[b13132 release builds](https://github.com/ggml-org/llama.cpp/releases/tag/b13132).

## Qwen3 4B (Performer notes)

The optional **Performer notes** feature downloads Qwen3 4B Instruct 2507
(quantised to GGUF Q4_K_M by Unsloth) and runs it with the same llama.cpp server.
Curator does not include or redistribute the model files. Qwen3 is Copyright © Alibaba
Cloud and licensed under the
[Apache License 2.0](https://huggingface.co/Qwen/Qwen3-4B-Instruct-2507/blob/main/LICENSE).
