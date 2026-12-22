import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { Button } from "@/components/ui/button";
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";

export function NotFound() {
  const { t } = useTranslation();
  return (
    <Empty className="mt-16">
      <title>{`${t("notFound.title")} · till`}</title>
      <EmptyHeader>
        <EmptyTitle className="text-heading-24">404</EmptyTitle>
        <EmptyDescription>{t("notFound.description")}</EmptyDescription>
      </EmptyHeader>
      <EmptyContent>
        <Button nativeButton={false} render={<Link to="/" />}>
          {t("notFound.home")}
        </Button>
      </EmptyContent>
    </Empty>
  );
}
