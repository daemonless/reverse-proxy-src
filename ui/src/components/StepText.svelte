<script lang="ts">
  // Highlights **UI labels** (buttons, menus, tabs) as bold soft-chip pills
  // and `literal values` (domains, paths, commands) as monospace inset pills,
  // without {@html}.
  let { text }: { text: string } = $props()

  type Token = { kind: 'text' | 'key' | 'code'; value: string }

  function tokenize(s: string): Token[] {
    const out: Token[] = []
    const re = /`([^`]+)`|\*\*([^*]+)\*\*/g
    let last = 0
    for (const m of s.matchAll(re)) {
      const idx = m.index ?? 0
      if (idx > last) out.push({ kind: 'text', value: s.slice(last, idx) })
      if (m[1] !== undefined) out.push({ kind: 'code', value: m[1] })
      else if (m[2] !== undefined) out.push({ kind: 'key', value: m[2] })
      last = idx + m[0].length
    }
    if (last < s.length) out.push({ kind: 'text', value: s.slice(last) })
    return out
  }

  const tokens = $derived(tokenize(text))
</script>

{#each tokens as tok}{#if tok.kind === 'key'}<strong class="step-key">{tok.value}</strong>{:else if tok.kind === 'code'}<code class="step-code">{tok.value}</code>{:else}{tok.value}{/if}{/each}
