import { DiffEditor, loader } from '@monaco-editor/react';
import * as monaco from 'monaco-editor';
import { FC } from 'react';

import { useTheme } from '@ui/features/common/theme/use-theme';

loader.config({ monaco });

export interface YamlDiffEditorProps {
  // The left-hand side of the diff.
  original: string;
  // The right-hand side of the diff.
  modified: string;
  height?: string;
  // Show the diff side by side (default) or inline.
  sideBySide?: boolean;
}

// A read-only, side-by-side (or inline) diff of two YAML documents.
const YamlDiffEditor: FC<YamlDiffEditorProps> = ({
  original,
  modified,
  height = '400px',
  sideBySide = true
}) => {
  const { isDark } = useTheme();

  return (
    <div
      // `nokey` opts this subtree out of React Flow's global key handling; see
      // the YAML editor for why.
      className='nokey'
      style={{
        border: `1px solid ${isDark ? '#2a3340' : '#d9d9d9'}`,
        height,
        overflow: 'hidden'
      }}
    >
      <DiffEditor
        theme={isDark ? 'vs-dark' : 'light'}
        language='yaml'
        original={original}
        modified={modified}
        height={height}
        options={{
          readOnly: true,
          originalEditable: false,
          renderSideBySide: sideBySide,
          // Keep side-by-side even in a narrow drawer.
          useInlineViewWhenSpaceIsLimited: false,
          hideUnchangedRegions: { enabled: true },
          minimap: { enabled: false },
          scrollBeyondLastLine: false,
          fontSize: 11
        }}
      />
    </div>
  );
};

export default YamlDiffEditor;
