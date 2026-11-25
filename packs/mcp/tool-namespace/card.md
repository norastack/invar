# PatternPack: `mcp/tool-namespace`

Scaffolds a Model Context Protocol (MCP) tool inside `tool/<namespace>/`:
1. **`PACK-MCP-STDOUT-PURE`** (`go.stdio-hygiene`): Guarantees zero accidental `fmt.Println` / `os.Stdout` writes that break `stdio` JSON-RPC framing.
2. **Model-Oriented `InputSchema` + `isError` Separation**: Distinguishes protocol errors from actionable tool errors (`CallToolResult{IsError: true}`) so AI clients can self-correct.
3. **`PACK-MCP-REACHABLE`**: Ensures every namespace package is registered into the server composition root.
