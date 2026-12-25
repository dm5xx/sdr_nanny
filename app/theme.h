// Colours for light and dark, following the Windows setting.
#pragma once
#include <QColor>
#include <QString>

struct Theme {
    QColor bg, side, card, line, field, text, muted, on, accent, accentHot, ok, okBg, warn, warnBg, bad, badBg;
    static const Theme &now();
    static void apply(); // sets palette and style sheet of the whole program
};
