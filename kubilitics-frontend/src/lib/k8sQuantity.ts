/**
 * Canonical parsers for Kubernetes resource quantity strings (CPU, memory).
 *
 * METRICS-2 (docs/PRODUCTION-RELIABILITY-AUDIT.md): before this module
 * existed, ~6 independent hand-rolled parsers across the frontend each
 * reimplemented this logic, several silently coercing invalid/missing input
 * to 0 (`parseFloat(x) || 0`-style) instead of signaling "unknown." That
 * decoupling is exactly how a page can show a corrupted/huge total memory
 * value while its percentage independently falls back to "0% used" — the
 * numerator and percentage paths fail independently instead of together.
 *
 * Both parsers return `null` — never `NaN`, never a silently-substituted 0 —
 * on missing or unparseable input, so callers can render an explicit
 * "unknown" state instead of a confidently-wrong number.
 */

/**
 * Full Kubernetes `resource.Quantity` grammar (apimachinery):
 *   <sign?><number><suffix>   where suffix is one of
 *     binary SI : Ki Mi Gi Ti Pi Ei
 *     decimal SI: n u m (none) k M G T P E   (K accepted too, leniently)
 *     decimal exponent: e<int> | E<int>       e.g. "129e6", "1.5E3"
 *
 * Valid quantities that this parser used to reject (returning null, which the
 * dashboard callers then coerced to 0) silently under-counted cluster memory:
 * exponent forms such as "129e6" and fractional suffixes such as "1500m". The
 * kubernetes docs themselves list `128974848, 129e6, 129M, 123Mi` as the same
 * quantity family, so a real cluster can legitimately report any of them.
 */
const SUFFIX_MULTIPLIERS: Record<string, number> = {
  Ki: 1024,
  Mi: 1024 ** 2,
  Gi: 1024 ** 3,
  Ti: 1024 ** 4,
  Pi: 1024 ** 5,
  Ei: 1024 ** 6,
  n: 1e-9,
  u: 1e-6,
  'µ': 1e-6,
  m: 1e-3,
  k: 1e3,
  K: 1e3,
  M: 1e6,
  G: 1e9,
  T: 1e12,
  P: 1e15,
  E: 1e18,
};

// exponent form is tried first so "1E3" is an exponent while a bare "1E" is exa.
const QUANTITY_PATTERN = new RegExp(
  '^([+-]?(?:\\d+(?:\\.\\d*)?|\\.\\d+))(?:([eE][+-]?\\d+)|(Ki|Mi|Gi|Ti|Pi|Ei|n|u|\u00b5|m|k|K|M|G|T|P|E))?$',
);

/** Parse any valid Kubernetes quantity into base units (bytes / cores). null if unparseable. */
function parseQuantityBase(input: string | number | null | undefined): number | null {
  if (input == null) return null;
  if (typeof input === 'number') return Number.isFinite(input) ? input : null;
  const s = input.trim();
  if (s === '' || s === '-') return null;
  const match = QUANTITY_PATTERN.exec(s);
  if (!match) return null;
  let value = Number.parseFloat(match[1]!);
  if (!Number.isFinite(value)) return null;
  if (match[2]) value *= 10 ** Number.parseInt(match[2].slice(1), 10);
  else if (match[3]) value *= SUFFIX_MULTIPLIERS[match[3]] ?? 1;
  return Number.isFinite(value) ? value : null;
}

/**
 * Parse a Kubernetes memory quantity (e.g. "256Mi", "1Gi", "512Ki",
 * "1073741824", "128M", "129e6") into bytes. Returns null — not 0, not NaN —
 * for missing, empty, "-", unparseable, or negative input (memory can't be
 * negative; that indicates upstream corruption, not a valid reading).
 */
export function parseK8sQuantityToBytes(input: string | number | null | undefined): number | null {
  const v = parseQuantityBase(input);
  return v == null || v < 0 ? null : v;
}

/**
 * Parse a Kubernetes CPU quantity (e.g. "250m", "1", "1.5", "500000000n",
 * "1500u", "2e3") into millicores. Returns null for missing, empty, "-",
 * unparseable, or negative input.
 */
export function parseK8sCpuToMillicores(input: string | number | null | undefined): number | null {
  const v = parseQuantityBase(input);
  if (v == null || v < 0) return null;
  const milli = v * 1000;
  return Number.isFinite(milli) ? milli : null;
}
