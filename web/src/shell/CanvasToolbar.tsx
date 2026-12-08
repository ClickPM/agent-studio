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
  { id: 'select', label: '选择', icon: MousePointer2 },
  { id: 'pan', label: '平移', icon: Hand },
  { id: 'rect', label: '矩形', icon: Square },
  { id: 'ellipse', label: '椭圆', icon: Circle },
  { id: 'polygon', label: '多边形', icon: Pentagon },
  { id: 'line', label: '直线', icon: Minus },
  { id: 'arrow', label: '箭头', icon: ArrowUpRight },
  { id: 'freehand', label: '画笔', icon: Pencil },
  { id: 'sticky', label: '便签', icon: StickyNote },
  { id: 'text', label: '文字', icon: Type },
  { id: 'frame', label: '画框', icon: Frame },
  { id: 'comment', label: '评论', icon: MessageSquare },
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
    <div className="canvas-toolbar" role="toolbar" aria-label="画布工具">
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
        <div className="canvas-toolbar-group sticky-colors" aria-label="便签颜色">
          {STICKY_COLORS.map((color) => (
            <button
              key={color}
              type="button"
              aria-label={`便签颜色 ${color}`}
              aria-pressed={stickyColor === color}
              className={cx('sticky-color', stickyColor === color && 'is-active')}
              style={{ background: color }}
              onClick={() => onStickyColorChange(color)}
            />
          ))}
        </div>
      ) : null}
      <div className="canvas-toolbar-group">
        <IconButton label="适应画面" onClick={onZoomToFit}><Maximize size={17} aria-hidden="true" /></IconButton>
        {actions}
      </div>
    </div>
  );
}
