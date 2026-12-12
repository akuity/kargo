import { Spin } from 'antd';
import React, { Suspense, FC } from 'react';

import type { YamlDiffEditorProps } from './yaml-diff-editor-lazy';

const LazyYamlDiffEditor = React.lazy(() => import('./yaml-diff-editor-lazy'));

export const YamlDiffEditor: FC<YamlDiffEditorProps> = (props) => (
  <Suspense
    fallback={
      <Spin description='Loading' size='small'>
        <div className='content py-8' />
      </Spin>
    }
  >
    <LazyYamlDiffEditor {...props} />
  </Suspense>
);
