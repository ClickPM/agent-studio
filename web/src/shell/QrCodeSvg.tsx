import { useMemo } from 'react';
import { encode } from 'uqr';

export function QrCodeSvg({
  value,
  size = 180,
  label = '二维码',
  className,
}: {
  value: string;
  size?: number;
  label?: string;
  className?: string;
}) {
  const { modules, pathData } = useMemo(() => {
    const result = encode(value, { ecc: 'M', border: 2 });
    const parts: string[] = [];
    for (let y = 0; y < result.size; y += 1) {
      const row = result.data[y];
      for (let x = 0; x < result.size; x += 1) {
        if (row[x]) {
          parts.push(`M${x},${y}h1v1h-1z`);
        }
      }
    }
    return { modules: result.size, pathData: parts.join('') };
  }, [value]);

  return (
    <svg
      role="img"
      aria-label={label}
      className={className}
      width={size}
      height={size}
      viewBox={`0 0 ${modules} ${modules}`}
      shapeRendering="crispEdges"
      xmlns="http://www.w3.org/2000/svg"
    >
      <rect width={modules} height={modules} fill="#ffffff" />
      <path d={pathData} fill="#111827" />
    </svg>
  );
}
