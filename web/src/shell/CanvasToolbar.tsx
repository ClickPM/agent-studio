import {
  ArrowUpRight,
  Circle,
  Frame,
  Hand,
  Maximize,
  MessageSquare,
  Minus,
  MousePointer2,
  Pencil,
  Pentagon,
  Square,
  StickyNote,
  Type,
  type LucideIcon,
} from 'lucide-react';
import type { ReactNode } from 'react';
import type { CanvasTool } from '../../packages/canvas-engine';
import { cx, IconButton } from './ui';

interface ToolDefinition {
  id: CanvasTool;
  label: string;
  icon: LucideIcon;
}

const TOOLS: ToolDefinition[] = [
  { id: 'select', label: 'Select', icon: MousePointer2 },
  { id: 'pan', label: 'Pan', icon: Hand },
  { id: 'rect', label: 'Rectangle', icon: Square },
  { id: 'ellipse', label: 'Ellipse', icon: Circle },
  { id: 'polygon', label: 'Polygon', icon: Pentagon },
  { id: 'line', label: 'Line', icon: Minus },
  { id: 'arrow', label: 'Arrow', icon: ArrowUpRight },
  { id: 'freehand', label: 'Freehand pen', icon: Pencil },
  { id: 'sticky', label: 'Sticky note', icon: StickyNote },
  { id: 'text', label: 'Text', icon: Type },
  { id: 'frame', label: 'Frame', icon: Frame },
  { id: 'comment', label: 'Comment', icon: MessageSquare },
];

export const STICKY_COLORS = ['#fef08a', '#bfdbfe', '#bbf7d0', '#fecaca', '#e9d5ff', '#ffffff'];

export function CanvasToolbar({
  tool,
  onToolChange,
  onZoomToFit,
  tools,
  stickyColor,
  onStickyColorChange,
  actions,
}: {
  tool: CanvasTool;
  onToolChange: (tool: CanvasTool) => void;
  onZoomToFit: () => void;
  tools?: CanvasTool[];
  stickyColor?: string;
  onStickyColorChange?: (color: string) => void;
  actions?: ReactNode;
}) {
  const visible = TOOLS.filter((item) => !tools || tools.includes(item.id));
  return (
    <div className="canvas-toolbar" role="toolbar" aria-label="Canvas tools">
      <div className="canvas-toolbar-group">
        {visible.map(({ id, label, icon: Icon }) => (
          <IconButton
            key={id}
            label={label}
            aria-pressed={tool === id}
            className={cx(tool === id && 'is-active')}
            onClick={() => onToolChange(id)}
          >
            <Icon size={17} strokeWidth={1.8} aria-hidden="true" />
          </IconButton>
        ))}
      </div>
      {onStickyColorChange && stickyColor ? (
        <div className="canvas-toolbar-group sticky-colors" aria-label="Sticky note colors">
          {STICKY_COLORS.map((color) => (
            <button
              key={color}
              type="button"
              aria-label={`Sticky color ${color}`}
              aria-pressed={stickyColor === color}
              className={cx('sticky-color', stickyColor === color && 'is-active')}
              style={{ background: color }}
              onClick={() => onStickyColorChange(color)}
            />
          ))}
        </div>
      ) : null}
      <div className="canvas-toolbar-group">
        <IconButton label="Zoom to fit" onClick={onZoomToFit}><Maximize size={17} aria-hidden="true" /></IconButton>
        {actions}
      </div>
    </div>
  );
}
