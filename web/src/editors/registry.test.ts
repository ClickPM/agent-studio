import { describe, expect, it } from 'vitest';
import appSource from '../App.tsx?raw';
import { DesignEditor } from './design/DesignEditor';
import { DesignSystemEditor } from './design-system/DesignSystemEditor';
import { WhiteboardEditor } from './whiteboard/WhiteboardEditor';
import { SlidesEditor } from './slides/SlidesEditor';
import { PageEditor } from './page/PageEditor';
import { DocsEditor } from './docs/DocsEditor';
import { SheetsEditor } from './sheets/SheetsEditor';
import { DataEditor } from './data/DataEditor';
import { MotionEditor } from './motion/MotionEditor';

const editors = [
  ['design', DesignEditor],
  ['design-system', DesignSystemEditor],
  ['whiteboard', WhiteboardEditor],
  ['slides', SlidesEditor],
  ['page', PageEditor],
  ['docs', DocsEditor],
  ['sheets', SheetsEditor],
  ['data', DataEditor],
  ['motion', MotionEditor],
] as const;

describe('built-in editor registry', () => {
  it('exports all nine real editor components', () => {
    expect(editors).toHaveLength(9);
    for (const [, component] of editors) expect(typeof component).toBe('function');
  });

  it('wires every built-in type without placeholder fallbacks', () => {
    for (const [type, component] of editors) {
      expect(appSource).toContain(`case '${type}': return <${component.name} {...editorProps} />;`);
    }
    expect(appSource).toContain('default: return <PageEditor {...editorProps} />;');
    for (const forbidden of ['Wave' + 'ThreeSlot', 'Wave' + ' 3', 'wave' + '-slot', 'editor' + ' integration']) {
      expect(appSource).not.toContain(forbidden);
    }
  });
});
