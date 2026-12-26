#include "theme.h"

#include <QApplication>
#include <QPalette>
#include <QSettings>
#include <QStyleHints>

static const Theme dark{"#15191c", "#0f1315", "#1d2327", "#303a40", "#12161a", "#e8edef", "#9aa7ae", "#06211d", "#45c4b0", "#63d6c4",
                        "#5ccb92", "#1a3328", "#ebb45c", "#38301d", "#f28b7d", "#3c2322", "#e8a13d", "#7fa9f5"};
static const Theme light{"#f4f6f7", "#e8edee", "#ffffff", "#d3dbde", "#f7f9fa", "#172024", "#56656d", "#ffffff", "#0b7a6e", "#096458",
                         "#17734a", "#ddf1e6", "#8a5200", "#faefd6", "#b3372a", "#fbe5e2", "#b05a00", "#2f5fc4"};

static QSettings store() { return QSettings(QSettings::defaultFormat(), QSettings::UserScope, "SDR-Nanny", "SDR-Nanny"); }

static bool &chosen() { // kept here: asked for with every picture
    static bool on = store().value("dark", true).toBool();
    return on;
}

bool Theme::isDark() { return chosen(); }

void Theme::setDark(bool on) {
    store().setValue("dark", chosen() = on);
    apply();
}

const Theme &Theme::now() { return isDark() ? dark : light; }

void Theme::apply() {
    // Also for what Windows draws: title bar and dialogs.
    qApp->styleHints()->setColorScheme(isDark() ? Qt::ColorScheme::Dark : Qt::ColorScheme::Light);
    const Theme &t = now();
    QPalette p;
    p.setColor(QPalette::Window, t.bg);
    p.setColor(QPalette::Base, t.field);
    p.setColor(QPalette::AlternateBase, t.card);
    p.setColor(QPalette::Button, t.card);
    for (auto r : {QPalette::WindowText, QPalette::Text, QPalette::ButtonText, QPalette::ToolTipText})
        p.setColor(r, t.text);
    p.setColor(QPalette::ToolTipBase, t.card);
    p.setColor(QPalette::PlaceholderText, t.muted);
    p.setColor(QPalette::Highlight, t.accent);
    p.setColor(QPalette::HighlightedText, t.on);
    p.setColor(QPalette::Accent, t.accent);
    qApp->setPalette(p);

    QString s = R"(
* { font-family: "Segoe UI"; font-size: 14px; }
QScrollArea, #page { background: @bg; border: none; }
#side { background: @side; }
#brand { font-size: 17px; font-weight: 600; }
#title { font-size: 25px; font-weight: 600; }
#head { font-size: 16px; font-weight: 600; }
#dial { font-size: 21px; font-weight: 600; }
#small { font-size: 12px; color: @muted; }
#warn { font-size: 12px; color: @warn; }
#error { font-size: 12px; color: @bad; }
#strong { font-weight: 600; }
#letter { background: @line; border-radius: 8px; font-weight: 600; }
#card { background: @card; border: 1px solid @line; border-radius: 10px; }
#rule { background: @line; border: none; max-height: 1px; min-height: 1px; }
#footer { border: none; border-top: 1px solid @line; background: @bg; }
QPushButton { background: @line; color: @text; border: 2px solid @line; border-radius: 7px; padding: 6px 16px; font-weight: 600; }
QPushButton:hover { border-color: @muted; }
QPushButton:focus { border-color: @text; }
QPushButton#primary { background: @accent; border-color: @accent; color: @on; }
QPushButton#primary:hover { background: @accentHot; border-color: @accentHot; }
QPushButton#primary:focus { border-color: @text; }
QPushButton:disabled, QPushButton#primary:disabled { background: transparent; border-color: @line; color: @muted; }
QPushButton#nav { background: transparent; border: none; border-left: 3px solid transparent; border-radius: 0; color: @muted; font-weight: 400;
  text-align: left; padding: 9px 14px; }
QPushButton#nav:hover { color: @text; background: @card; }
QPushButton#nav:focus { color: @text; text-decoration: underline; }
QPushButton#nav:checked { color: @text; background: @card; border-left-color: @accent; font-weight: 600; }
QPushButton#tab, QPushButton#chip { background: @card; border: 2px solid @card; border-radius: 15px; color: @muted; font-weight: 400; padding: 4px 13px; }
QPushButton#tab:hover, QPushButton#chip:hover { color: @text; }
QPushButton#tab:focus, QPushButton#chip:focus { border-color: @text; }
QPushButton#chip:checked { border-color: @muted; color: @text; }
QPushButton#round { padding: 0; font-size: 18px; background: @card; border: 1px solid @line; }
QPushButton#round:hover { border-color: @muted; }
QPushButton#round:focus { border-color: @text; }
QPushButton#tab:checked { background: @accent; border-color: @accent; color: @on; }
QPushButton#tab:checked:focus { border-color: @text; }
QLineEdit, QComboBox { background: @field; color: @text; border: 1px solid @line; border-radius: 7px; padding: 6px 10px; }
QLineEdit:hover, QComboBox:hover { border-color: @muted; }
QLineEdit:focus, QComboBox:focus { border-color: @accent; }
QComboBox QLineEdit { border: none; padding: 0; background: transparent; }
QComboBox::drop-down { border: none; width: 28px; }
QComboBox QAbstractItemView { background: @card; color: @text; border: 1px solid @line; selection-background-color: @accent; selection-color: @on; }
QPlainTextEdit { background: @card; border: 1px solid @line; border-radius: 10px; padding: 8px; font-family: Consolas; font-size: 13px; }
QSlider { min-height: 24px; }
QSlider::groove:horizontal { height: 4px; border-radius: 2px; background: @line; }
QSlider::sub-page:horizontal { height: 4px; border-radius: 2px; background: @accent; }
QSlider::handle:horizontal { width: 16px; height: 16px; margin: -6px 0; border-radius: 8px; background: @accent; }
QSlider::handle:horizontal:hover, QSlider::handle:horizontal:focus { background: @text; }
QScrollBar:vertical { background: transparent; width: 12px; margin: 2px; }
QScrollBar::handle:vertical { background: @line; border-radius: 4px; min-height: 32px; }
QScrollBar::handle:vertical:hover { background: @muted; }
QScrollBar::add-line, QScrollBar::sub-line { height: 0; }
QScrollBar::add-page, QScrollBar::sub-page { background: transparent; }
)";
    // the longer name first: @accent is the start of @accentHot
    const std::pair<const char *, QColor> names[] = {{"@accentHot", t.accentHot}, {"@accent", t.accent}, {"@bg", t.bg}, {"@side", t.side},
        {"@card", t.card}, {"@line", t.line}, {"@field", t.field}, {"@text", t.text}, {"@muted", t.muted}, {"@on", t.on}, {"@warn", t.warn}, {"@bad", t.bad}};
    for (const auto &[name, color] : names)
        s.replace(name, color.name());
    qApp->setStyleSheet(s);
}
