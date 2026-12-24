/** The name that a network device starts with: the owner finds a lost phone in a list by it. */
export function deviceNameSuggestion(agent: string): string {
  const known = ['iPhone', 'iPad', 'Android', 'Mac', 'Windows', 'Linux'];
  return known.find((name) => agent.includes(name)) ?? 'Browser';
}
