// The colours, the same as in the web interface of caesar. There is only a dark design (user decision).
#pragma once
#include <QColor>
#include <QString>

struct Theme {
    QColor bg, header, card, line, field, text, muted, on, accent, accentHot, gold, ok, okBg, warn, warnBg, bad, badBg, web888, openwebrx;
    static const Theme &now();
    static void apply(); // sets palette and style sheet of the whole program
};
