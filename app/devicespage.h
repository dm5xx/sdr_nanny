// The devices with a switch each: only what is switched on is searched and shown.
#pragma once
#include <QHash>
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
        QString key, title;
        QPushButton *configure;
        Toggle *on;
    };
    struct Maker { // folds its devices away
        QString name;
        QPushButton *head;
        Card *body;
        QList<Row> rows;
    };
    void build();
    SettingsPage *settings;
    QVBoxLayout *box;
    QWidget *list = nullptr;
    QJsonArray shown;
    QList<Maker> makers;
    QHash<QString, bool> opened; // what the user has opened or closed, until the program ends
};
