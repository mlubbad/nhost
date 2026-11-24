import {
  PortalProvider,
  Tooltip,
  tryParseJSONC,
  useDragResize,
  useGraphiQL,
  useGraphiQLSettings,
} from '@graphiql/react';
import debounce from 'lodash.debounce';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useClearStaleResponses } from '@/features/orgs/projects/graphql/common/hooks/useClearStaleResponses';
import { useDocExplorerSync } from '@/features/orgs/projects/graphql/common/hooks/useDocExplorerSync';
import { useSchemaRefresh } from '@/features/orgs/projects/graphql/common/hooks/useSchemaRefresh';
import type { GraphQLPlaygroundSelection } from '@/features/orgs/projects/graphql/common/utils/composeRequestHeaders';
import { cn } from '@/lib/utils';
import { useThemePreference } from '@/providers/Theme';
import DividerGrip from './DividerGrip';
import MobilePlaygroundBar from './MobilePlaygroundBar';
import PlaygroundHeader from './PlaygroundHeader';
import QueryPane from './QueryPane';
import ResponsePane from './ResponsePane';
import SessionTabs from './SessionTabs';
import type { PlaygroundPanelTab, PlaygroundRequest } from './types';

interface PlaygroundLayoutProps {
  request: PlaygroundRequest;
  /** Called when the user or role changes. */
  onSelectionChange: (selection: GraphQLPlaygroundSelection) => void;
  /** Called with the parsed Headers tab once it holds a valid object. */
  onHeaderChange: (headers: Record<string, unknown>) => void;
}

/**
 * The playground's panes: the query on the left, and on the right the
 * response, history and docs as tabs. Must be inside `GraphiQLProvider`.
 */
export default function PlaygroundLayout({
  request,
  onSelectionChange,
  onHeaderChange,
}: PlaygroundLayoutProps) {
  useDocExplorerSync();
  useSchemaRefresh();
  useClearStaleResponses(request.selection);

  const [tab, setTab] = useState<PlaygroundPanelTab>('response');
  // On a phone only one pane fits: the query, or the response pane on its
  // Response, History or Docs tab. Desktop shows both and ignores this.
  const [showQuery, setShowQuery] = useState(true);
  const isFetching = useGraphiQL((state) => state.isFetching);
  const containerRef = useRef<HTMLDivElement>(null);
  const [portalContainer, setPortalContainer] = useState<HTMLElement | null>(
    null,
  );
  const { resolvedTheme } = useThemePreference();
  // Puts GraphiQL's theme on the container and on the Monaco editors.
  const { theme, setTheme } = useGraphiQLSettings(containerRef);
  const panes = useDragResize({
    direction: 'horizontal',
    storageKey: 'editorFlex',
  });

  // GraphiQL follows the dashboard's theme.
  useEffect(() => {
    if (theme !== resolvedTheme) {
      setTheme(resolvedTheme);
    }
  }, [resolvedTheme, setTheme, theme]);

  function showPanel(nextTab: PlaygroundPanelTab) {
    setTab(nextTab);
    setShowQuery(false);
  }

  // A run shows its response, whichever tab was open.
  useEffect(() => {
    if (isFetching) {
      setTab('response');
      setShowQuery(false);
    }
  }, [isFetching]);

  const handleEditHeaders = useMemo(
    () =>
      debounce((headers: string) => {
        try {
          onHeaderChange(tryParseJSONC(headers) ?? {});
        } catch {
          // Not valid yet (e.g. while typing): keep the last valid headers.
        }
      }, 200),
    [onHeaderChange],
  );

  useEffect(() => () => handleEditHeaders.cancel(), [handleEditHeaders]);

  return (
    <Tooltip.Provider>
      <PortalProvider container={portalContainer}>
        <div
          ref={(node) => {
            containerRef.current = node;
            setPortalContainer(node);
          }}
          className="graphiql-container flex flex-col"
        >
          <PlaygroundHeader onSelectionChange={onSelectionChange} />

          <MobilePlaygroundBar
            showQuery={showQuery}
            tab={tab}
            onShowQuery={() => setShowQuery(true)}
            onShowPanel={showPanel}
          />

          <SessionTabs />

          {/* On a phone the shown pane takes the whole width, over the sizes
              the divider sets inline. */}
          <div className="flex min-h-0 flex-1 px-4 pt-2 pb-4">
            <div
              ref={panes.firstRef}
              className={cn(
                'max-md:!flex-[1_1_100%] min-w-0',
                !showQuery && 'max-md:hidden',
              )}
            >
              <QueryPane
                request={request}
                onEditHeaders={handleEditHeaders}
                onOpenDocs={() => showPanel('docs')}
              />
            </div>

            <div
              ref={panes.dragBarRef}
              aria-hidden="true"
              className="playground-divider playground-divider-x hidden w-4 shrink-0 cursor-col-resize md:block"
            >
              <DividerGrip />
            </div>

            <div
              ref={panes.secondRef}
              className={cn(
                'max-md:!flex-[1_1_100%] min-w-0',
                showQuery && 'max-md:hidden',
              )}
            >
              <ResponsePane tab={tab} onTabChange={setTab} />
            </div>
          </div>
        </div>
      </PortalProvider>
    </Tooltip.Provider>
  );
}
