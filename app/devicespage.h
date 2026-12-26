// The devices with a switch each: only what is switched on is searched and shown.
#pragma once
#include <QScrollArea>

#include "settingspage.h"

class DevicesPage : public QScrollArea {
    Q_OBJECT
public:
    explicit DevicesPage(SettingsPage *settings);
    void refresh();

signals:
    void configure(const QString &title);

private:
    struct Row {
        QString key;
        QPushButton *configure;
        Toggle *on;
    };
    SettingsPage *settings;
    Card *card;
    QWidget *list = nullptr;
    QJsonArray shown;
    QList<Row> rows;
};
