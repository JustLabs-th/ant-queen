/**
 * The aliases a person could use right now: they point at one of the registered engines and at least
 * one policy lists them. Only this shows that "Let people use it" is done; nothing else tells.
 */
export function reachableAliases(
  aliases: Record<string, { provider: string }>,
  engineNames: string[],
  policies: { allowed_models: string[] }[],
): string[] {
  const allowed = new Set(policies.flatMap((p) => p.allowed_models));
  return Object.entries(aliases)
    .filter(([name, model]) => engineNames.includes(model.provider) && allowed.has(name))
    .map(([name]) => name)
    .sort();
}
