import type { CSSProperties } from 'react';
import brandMarkUrl from '../assets/brand-mark.png';
import dataIcon from '../assets/types/type-data.png';
import designIcon from '../assets/types/type-design.png';
import docsIcon from '../assets/types/type-docs.png';
import dsIcon from '../assets/types/type-ds.png';
import motionIcon from '../assets/types/type-motion.png';
import pageIcon from '../assets/types/type-page.png';
import sheetsIcon from '../assets/types/type-sheets.png';
import slidesIcon from '../assets/types/type-slides.png';
import whiteboardIcon from '../assets/types/type-whiteboard.png';
import { cx } from './ui';

export const PRODUCT_NAME = 'Artifact Studio';

export function BrandMark({ size = 28, className }: { size?: number; className?: string }) {
  return (
    <img
      className={cx('brand-mark', className)}
      src={brandMarkUrl}
      width={size}
      height={size}
      alt=""
      aria-hidden="true"
      draggable={false}
    />
  );
}

export interface TypeMeta {
  label: string;
  description: string;
  icon: string;
  /** Foreground ink; the tile tint is mixed from it so both themes work. */
  ink: string;
}

/** Display metadata for the nine built-in artifact types, in catalogue order. */
export const TYPE_META: Record<string, TypeMeta> = {
  design: { label: '设计稿', description: '画板与原型', icon: designIcon, ink: '#6a3fc2' },
  'design-system': { label: '设计系统', description: '令牌与组件', icon: dsIcon, ink: '#1d8150' },
  slides: { label: '幻灯片', description: '演示文稿', icon: slidesIcon, ink: '#8a5a07' },
  whiteboard: { label: '白板', description: '便签与连线', icon: whiteboardIcon, ink: '#7a6200' },
  docs: { label: '文档', description: '富文本协作', icon: docsIcon, ink: '#424a58' },
  sheets: { label: '表格', description: '公式与图表', icon: sheetsIcon, ink: '#1d6b45' },
  data: { label: '数据看板', description: '数据集与图表', icon: dataIcon, ink: '#1f6a8a' },
  motion: { label: '动效', description: '时间轴动画', icon: motionIcon, ink: '#a3305f' },
  page: { label: '网页', description: 'HTML 页面', icon: pageIcon, ink: '#2a55cf' },
};

export const BUILTIN_TYPE_ORDER = Object.keys(TYPE_META);

/** Chinese label for a type id, falling back to the registry name for custom types. */
export function typeLabel(type: string, registryName?: string): string {
  return TYPE_META[type]?.label ?? registryName ?? type;
}

/** The generated type icon, recolored through a CSS mask, on a tinted tile. */
export function TypeGlyph({ type, size = 'md', className }: { type: string; size?: 'sm' | 'md' | 'lg'; className?: string }) {
  const meta = TYPE_META[type];
  const style = { '--type-ink': meta?.ink ?? '#626a7a' } as CSSProperties;
  return (
    <span className={cx('type-glyph', `type-glyph-${size}`, className)} style={style} aria-hidden="true">
      {meta ? (
        <span
          className="type-glyph-icon"
          style={{ WebkitMaskImage: `url(${meta.icon})`, maskImage: `url(${meta.icon})` }}
        />
      ) : (
        <span className="type-glyph-fallback">{type.slice(0, 1).toUpperCase()}</span>
      )}
    </span>
  );
}

const PROJECT_COLORS = ['#3563e9', '#1d9e5c', '#e0a019', '#a259e6', '#e0567a', '#1f8fb0', '#7a8597'];

/** A stable color per project, derived from its slug. */
export function projectColor(slug: string): string {
  let hash = 0;
  for (let index = 0; index < slug.length; index += 1) {
    hash = (hash * 31 + slug.charCodeAt(index)) >>> 0;
  }
  return slug === 'default' ? PROJECT_COLORS[0] : PROJECT_COLORS[hash % PROJECT_COLORS.length];
}

const ACTION_LABELS: Record<string, string> = {
  create: '创建',
  publish: '发布',
  edit: '编辑',
  rollback: '回滚',
  file: '写入文件',
  dc_patch: '画布编辑',
  data: '更新数据',
  csv_import: '导入 CSV',
  ds_generate: '生成设计系统',
  ds_install: '同步设计系统',
  taste: '提取风格',
  migrate: '迁移',
  open: '打开',
  'artifact.update': '更新',
  'artifact.delete': '删除',
  'artifact.restore': '恢复',
  'project.create': '新建项目',
  'project.update': '更新项目',
  share_created: '创建分享',
  share_revoked: '撤销分享',
};

export type ActionTone = 'success' | 'accent' | 'warning' | 'danger' | 'neutral';

export function actionLabel(action: string): string {
  return ACTION_LABELS[action] ?? action;
}

export function actionTone(action: string): ActionTone {
  if (action === 'publish' || action === 'create' || action === 'project.create' || action === 'artifact.restore') return 'success';
  if (action === 'artifact.delete' || action === 'share_revoked') return 'danger';
  if (action === 'rollback' || action === 'ds_install' || action === 'migrate') return 'warning';
  if (action === 'open' || action === 'share_created') return 'neutral';
  return 'accent';
}
