import { useEffect, useState, type FormEvent } from 'react';
import { Download, FileOutput } from 'lucide-react';
import { studioClient } from '../api/client';
import type { ArtifactRecord, ExportResultRecord, TypeSpecRecord } from '../editors/types';
import { Button, Field, Modal, Spinner, cx, formatBytes } from './ui';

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

  const downloadUrl = result
    ? result.downloadUrl ?? `/files/${encodeURIComponent(artifact.id)}/${result.path.split('/').filter(Boolean).map(encodeURIComponent).join('/')}`
    : '';

  return (
    <Modal title={`Export ${artifact.title}`} description="Render a real file with the daemon's artifact exporter." onClose={onClose} className="export-modal">
      <form onSubmit={submit} className="modal-form">
        <Field label="Format">
          <div className="export-formats" role="radiogroup" aria-label="Export format">
            {formats.map((item) => (
              <button key={item} type="button" role="radio" aria-checked={format === item} className={cx('export-format', format === item && 'is-active')} onClick={() => { setFormat(item); setResult(null); }}>
                <FileOutput size={18} aria-hidden="true" />
                <span>{item}</span>
              </button>
            ))}
          </div>
        </Field>
        {imageLike || motionLike ? (
          <div className="form-grid-two">
            <Field label="Width (px)"><input type="number" min="1" value={width} onChange={(event) => setWidth(event.target.value)} required /></Field>
            <Field label="Height (px)"><input type="number" min="1" value={height} onChange={(event) => setHeight(event.target.value)} required /></Field>
          </div>
        ) : null}
        {imageLike ? (
          <Field label="Theme">
            <select value={theme} onChange={(event) => setTheme(event.target.value as 'dark' | 'light')}>
              <option value="light">Light</option>
              <option value="dark">Dark</option>
            </select>
          </Field>
        ) : null}
        {documentLike ? (
          <label className="ui-checkbox"><input type="checkbox" checked={landscape} onChange={(event) => setLandscape(event.target.checked)} /> Landscape orientation</label>
        ) : null}
        {motionLike ? (
          <div className="form-grid-two">
            <Field label="Frames per second"><input type="number" min="1" max="120" value={fps} onChange={(event) => setFps(event.target.value)} required /></Field>
            <Field label="Duration (seconds)"><input type="number" min="0.1" step="0.1" value={durationSec} onChange={(event) => setDurationSec(event.target.value)} required /></Field>
          </div>
        ) : null}
        {sheetLike ? <Field label="Sheet name"><input value={sheetName} onChange={(event) => setSheetName(event.target.value)} placeholder="All sheets" /></Field> : null}
        {error ? <div className="inline-error" role="alert">{error}</div> : null}
        {result ? (
          <div className="export-result" role="status">
            <div>
              <strong>{result.format.toUpperCase()} ready</strong>
              <span>{formatBytes(result.size)} · {result.mimeType}</span>
              <code>{result.path}</code>
            </div>
            <Button variant="primary" type="button" onClick={() => { window.location.href = downloadUrl; }}><Download size={15} aria-hidden="true" /> Download</Button>
          </div>
        ) : null}
        <div className="modal-actions">
          <Button variant="ghost" type="button" onClick={onClose}>Close</Button>
          <Button variant="primary" type="submit" disabled={busy}>{busy ? <Spinner label="Exporting" /> : <Download size={15} aria-hidden="true" />} Export {format.toUpperCase()}</Button>
        </div>
      </form>
    </Modal>
  );
}
