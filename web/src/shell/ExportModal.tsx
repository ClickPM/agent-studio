import { useEffect, useState, type FormEvent } from 'react';
import { Download } from 'lucide-react';
import { studioClient } from '../api/client';
import type { ArtifactRecord, ExportResultRecord, TypeSpecRecord } from '../editors/types';
import { Button, Field, Modal, Segmented, Spinner, cx, formatBytes } from './ui';

const FORMAT_LABELS: Record<string, { name: string; description: string }> = {
  pdf: { name: 'PDF', description: '打印分发' },
  pptx: { name: 'PPTX', description: 'PowerPoint' },
  docx: { name: 'DOCX', description: 'Word 文档' },
  html: { name: 'HTML', description: '单文件网页' },
  'figma-html': { name: 'Figma', description: '可导入 HTML' },
  png: { name: 'PNG', description: '图片' },
  svg: { name: 'SVG', description: '矢量图' },
  zip: { name: 'ZIP', description: '源文件包' },
  css: { name: 'CSS', description: '令牌样式表' },
  'design-md': { name: 'DESIGN.md', description: '设计说明' },
  json: { name: 'JSON', description: '结构化数据' },
  md: { name: 'MD', description: 'Markdown' },
  xlsx: { name: 'XLSX', description: 'Excel 工作簿' },
  csv: { name: 'CSV', description: '逗号分隔' },
  mp4: { name: 'MP4', description: '视频' },
  gif: { name: 'GIF', description: '动图' },
};

function formatName(format: string): string {
  return FORMAT_LABELS[format]?.name ?? format.toUpperCase();
}

export function ExportModal({
  artifact,
  typeSpec,
  defaultFormat,
  onClose,
}: {
  artifact: ArtifactRecord;
  typeSpec: TypeSpecRecord | undefined;
  defaultFormat?: string;
  onClose: () => void;
}) {
  const formats = typeSpec?.exports ?? ['zip'];
  const [format, setFormat] = useState(formats.includes(defaultFormat ?? '') ? defaultFormat! : formats[0]);
  const [width, setWidth] = useState(String(typeSpec?.defaultWidth ?? 1440));
  const [height, setHeight] = useState(String(typeSpec?.defaultHeight ?? 900));
  const [theme, setTheme] = useState<'dark' | 'light'>('light');
  const [landscape, setLandscape] = useState(true);
  const [fps, setFps] = useState('30');
  const [durationSec, setDurationSec] = useState('5');
  const [sheetName, setSheetName] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<ExportResultRecord | null>(null);

  useEffect(() => {
    if (defaultFormat && formats.includes(defaultFormat)) setFormat(defaultFormat);
  }, [defaultFormat, formats]);

  const imageLike = format === 'png' || format === 'pdf';
  const motionLike = format === 'mp4' || format === 'gif';
  const documentLike = format === 'pdf' || format === 'pptx' || format === 'docx';
  const sheetLike = format === 'csv' || format === 'xlsx';

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setBusy(true);
    setError(null);
    setResult(null);
    const options: Record<string, unknown> = {};
    if (imageLike) {
      options.width = Number(width);
      options.height = Number(height);
      options.theme = theme;
    }
    if (documentLike) options.landscape = landscape;
    if (motionLike) {
      options.fps = Number(fps);
      options.durationSec = Number(durationSec);
      options.width = Number(width);
      options.height = Number(height);
    }
    if (sheetLike && sheetName.trim()) options.sheetName = sheetName.trim();
    try {
      setResult(await studioClient.exportArtifact(artifact.id, format, options));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause));
    } finally {
      setBusy(false);
    }
  };

  const downloadUrl = result?.downloadUrl ?? '';

  return (
    <Modal
      title={`导出「${artifact.title}」`}
      description={`由本地守护进程渲染真实文件，基于当前版本 v${artifact.currentVersion ?? 1}。`}
      onClose={onClose}
      className="export-modal"
      wide
    >
      <form onSubmit={submit} className="modal-form">
        <div className="ui-field">
          <span className="ui-field-label">格式</span>
          <div className="export-formats" role="radiogroup" aria-label="导出格式">
            {formats.map((item) => (
              <button
                key={item}
                type="button"
                role="radio"
                aria-checked={format === item}
                className={cx('export-format', format === item && 'is-active')}
                onClick={() => {
                  setFormat(item);
                  setResult(null);
                }}
              >
                <strong>{formatName(item)}</strong>
                <span>{FORMAT_LABELS[item]?.description ?? item}</span>
              </button>
            ))}
          </div>
        </div>
        {imageLike || motionLike ? (
          <div className="form-grid-two">
            <Field label="宽度（px）"><input type="number" min="1" value={width} onChange={(event) => setWidth(event.target.value)} required /></Field>
            <Field label="高度（px）"><input type="number" min="1" value={height} onChange={(event) => setHeight(event.target.value)} required /></Field>
          </div>
        ) : null}
        {imageLike || documentLike ? (
          <div className="export-options-row">
            {imageLike ? (
              <div className="ui-field">
                <span className="ui-field-label">主题</span>
                <Segmented
                  label="导出主题"
                  value={theme}
                  onChange={setTheme}
                  options={[
                    { value: 'light', label: '浅色' },
                    { value: 'dark', label: '深色' },
                  ]}
                />
              </div>
            ) : null}
            {documentLike ? (
              <label className="ui-checkbox"><input type="checkbox" checked={landscape} onChange={(event) => setLandscape(event.target.checked)} /> 横向页面</label>
            ) : null}
          </div>
        ) : null}
        {motionLike ? (
          <div className="form-grid-two">
            <Field label="帧率（fps）"><input type="number" min="1" max="120" value={fps} onChange={(event) => setFps(event.target.value)} required /></Field>
            <Field label="时长（秒）"><input type="number" min="0.1" step="0.1" value={durationSec} onChange={(event) => setDurationSec(event.target.value)} required /></Field>
          </div>
        ) : null}
        {sheetLike ? <Field label="工作表"><input value={sheetName} onChange={(event) => setSheetName(event.target.value)} placeholder="全部工作表" /></Field> : null}
        {error ? <div className="inline-error" role="alert">{error}</div> : null}
        {result ? (
          <div className="export-result" role="status">
            <span className="export-result-badge">{formatName(result.format)}</span>
            <div>
              <strong>{result.path.split('/').pop() || result.path}</strong>
              <span>{formatBytes(result.size)} · {result.mimeType} · 刚刚生成</span>
            </div>
            <Button variant="secondary" type="button" disabled={!downloadUrl} onClick={() => { if (downloadUrl) window.location.href = downloadUrl; }}>
              <Download size={14} aria-hidden="true" /> 下载
            </Button>
          </div>
        ) : null}
        <div className="modal-actions">
          <Button variant="secondary" type="button" onClick={onClose}>关闭</Button>
          <Button variant="primary" type="submit" disabled={busy}>{busy ? <Spinner label="正在导出" /> : <Download size={15} aria-hidden="true" />} 导出 {formatName(format)}</Button>
        </div>
      </form>
    </Modal>
  );
}
