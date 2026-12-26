// Colours for light and dark, dark unless the user switches it off.
#pragma once
#include <QColor>
#include <QString>

struct Theme {
    QColor bg, side, card, line, field, text, muted, on, accent, accentHot, ok, okBg, warn, warnBg, bad, badBg, web888, openwebrx;
    static const Theme &now();
    static bool isDark();
    static void setDark(bool on); // remembered for the next start
    static void apply(); // sets palette and style sheet of the whole program
};
