import * as React from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import {
  Nav,
  NavExpandable,
  NavItem,
  NavList,
  PageSidebar,
  PageSidebarBody,
} from '@patternfly/react-core';

import { useSession } from '@osac/ui-components/hooks/use-session';
import { useTranslation } from '@osac/ui-components/hooks/useTranslation';

import { type NavLink, isNavSection, navRowsForRole } from './shellNav';

const ShellNavItem = ({ item }: { item: NavLink }) => {
  const location = useLocation();
  const navigate = useNavigate();

  if (item.external) {
    return (
      <NavItem itemId={item.id} to={item.external.url} target="_blank" rel="noopener noreferrer">
        {item.label}
      </NavItem>
    );
  }

  return (
    <NavItem
      itemId={item.id}
      isActive={location.pathname === item.path || location.pathname.startsWith(item.path + '/')}
      to={item.path}
      onClick={(e) => {
        e.preventDefault();
        navigate(item.path);
      }}
    >
      {item.label}
    </NavItem>
  );
};

export const ShellSidebar = () => {
  const { role, enabledServices, consoleURL } = useSession();
  const { t } = useTranslation();

  const navRows = React.useMemo(
    () => navRowsForRole(role, t, enabledServices, consoleURL),
    [role, t, enabledServices, consoleURL],
  );

  return (
    <PageSidebar>
      <PageSidebarBody usePageInsets isFilled>
        <Nav aria-label="Primary navigation">
          <NavList>
            {navRows.map((row) => {
              if (isNavSection(row)) {
                return (
                  <NavExpandable key={row.id} title={row.label}>
                    {row.children.map((item) => (
                      <ShellNavItem key={item.id} item={item} />
                    ))}
                  </NavExpandable>
                );
              }
              return <ShellNavItem key={row.id} item={row} />;
            })}
          </NavList>
        </Nav>
      </PageSidebarBody>
    </PageSidebar>
  );
};
